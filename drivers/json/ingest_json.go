package json

import (
	"bytes"
	"context"
	stdj "encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"time"

	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/ioz/scannerz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/lg/lgm"
	"github.com/neilotoole/sq/libsq/files"
	"github.com/neilotoole/sq/libsq/source/drivertype"
)

// DetectJSON returns a files.TypeDetectFunc that can detect JSON.
func DetectJSON(sampleSize int) files.TypeDetectFunc {
	// REVISIT: is DetectJSON actually working properly? Needs more tests.
	return func(ctx context.Context, newRdrFn files.NewReaderFunc) (detected drivertype.Type, score float32,
		err error,
	) {
		log := lg.FromContext(ctx)
		start := time.Now()
		defer func() {
			log.Debug("JSON detection complete", lga.Elapsed, time.Since(start), lga.Score, score)
		}()

		var r1, r2, r3 io.ReadCloser

		r1, err = newRdrFn(ctx)
		if err != nil {
			return drivertype.None, 0, errz.Err(err)
		}
		defer lg.WarnIfCloseError(log, lgm.CloseFileReader, r1)
		if cannotBeJSON(r1) {
			return drivertype.None, 0, nil
		}

		r2, err = newRdrFn(ctx)
		if err != nil {
			return drivertype.None, 0, errz.Err(err)
		}
		defer lg.WarnIfCloseError(log, lgm.CloseFileReader, r2)

		dec := stdj.NewDecoder(r2)
		var tok stdj.Token
		tok, err = dec.Token()
		if err != nil {
			return drivertype.None, 0, nil
		}

		delim, ok := tok.(stdj.Delim)
		if !ok {
			return drivertype.None, 0, nil
		}

		switch delim {
		default:
			return drivertype.None, 0, nil
		case leftBrace:
			// The input is a single JSON object
			r3, err = newRdrFn(ctx)

			// buf gets a copy of what is read from r2
			buf := &buffer{}

			if err != nil {
				return drivertype.None, 0, errz.Err(err)
			}
			defer lg.WarnIfCloseError(log, lgm.CloseFileReader, r3)

			dec = stdj.NewDecoder(io.TeeReader(r3, buf))
			var m map[string]any
			err = dec.Decode(&m)
			if err != nil {
				return drivertype.None, 0, nil
			}

			if dec.More() {
				// The input is supposed to be just a single object, so
				// it shouldn't have more tokens
				return drivertype.None, 0, nil
			}

			// If the input is all on a single line, then it could be
			// either JSON or JSONL. For single-line input, prefer JSONL.
			lineCount := scannerz.LineCount(ctx, bytes.NewReader(buf.b), true)
			switch lineCount {
			case -1:
				// should never happen
				return drivertype.None, 0, errz.New("unknown problem reading JSON input")
			case 0:
				// should never happen
				return drivertype.None, 0, errz.New("JSON input is empty")
			case 1:
				// If the input is a JSON object on a single line, it could
				// be TypeJSON or TypeJSONL. In deference to TypeJSONL, we
				// return 0.9 instead of 1.0
				return drivertype.JSON, 0.9, nil
			default:
				return drivertype.JSON, 1.0, nil
			}

		case leftBracket:
			// The input is one or more JSON objects inside an array
		}

		r3, err = newRdrFn(ctx)
		if err != nil {
			return drivertype.None, 0, errz.Wrap(err, "json")
		}
		defer lg.WarnIfCloseError(log, lgm.CloseFileReader, r3)

		sc := newObjectInArrayScanner(log, r3)
		var validObjCount int
		var obj map[string]any

		for {
			select {
			case <-ctx.Done():
				return drivertype.None, 0, ctx.Err()
			default:
			}

			obj, _, err = sc.next()
			if err != nil {
				return drivertype.None, 0, ctx.Err()
			}

			if obj == nil { // end of input
				break
			}

			validObjCount++
			if validObjCount >= sampleSize {
				// The sample may end partway through a JSONA row of objects.
				// Rank it below complete JSONA rows but above a CSV guess.
				return drivertype.JSON, 0.95, nil
			}
		}

		if validObjCount > 0 {
			return drivertype.JSON, 1.0, nil
		}

		return drivertype.None, 0, nil
	}
}

func ingestJSON(ctx context.Context, job *ingestJob) error {
	return ingestObjects(ctx, job, "JSON", func(r io.Reader) nextObject {
		return newObjectInArrayScanner(lg.FromContext(ctx), r).next
	})
}

// objectsInArrayScanner scans JSON text that consists of an array of
// JSON objects, returning the decoded object and the chunk of JSON
// that it was scanned from. Example input: [{a:1},{a:2},{a:3}].
type objectsInArrayScanner struct {
	log *slog.Logger
	// buf will get all the data that the JSON decoder reads.
	// buf's role is to keep track of JSON text that has already been
	// consumed by dec, so that we can return the raw JSON chunk
	// when returning its object. Note that on each invocation
	// of next, the buffer is trimmed, otherwise it would grow
	// unbounded.
	buf *buffer

	// dec is the stdlib json decoder.
	dec *stdj.Decoder

	// bufOffset is the offset of buf's byte slice relative to the
	// entire input stream. This is necessary given that we trim
	// buf to prevent unbounded growth.
	bufOffset int

	// curDecPos is the current position of the decoder in the
	// input stream.
	curDecPos int

	// prevDecPos holds the previous position of the decoder
	// in the input stream.
	prevDecPos int

	// objCount is the count of objects processed by method next.
	objCount int

	// finished is true once the end of the input has been checked.
	finished bool
}

// newObjectInArrayScanner returns a new instance that
// reads from r.
func newObjectInArrayScanner(log *slog.Logger, r io.Reader) *objectsInArrayScanner {
	buf := &buffer{b: []byte{}}
	// Everything that dec reads from r is written
	// to buf via the TeeReader.
	dec := stdj.NewDecoder(io.TeeReader(&stickyErrReader{r: r}, buf))
	dec.UseNumber()

	return &objectsInArrayScanner{log: log, buf: buf, dec: dec}
}

// next scans the next object from the reader. The returned chunk holds
// the raw JSON that the obj was decoded from. When no more objects,
// obj and chunk are nil.
func (s *objectsInArrayScanner) next() (obj map[string]any, chunk []byte, err error) {
	if s.bufOffset == 0 {
		// This is only invoked on the first call to next().

		// The first token must be left-bracket '['
		err = requireDelimToken(s.dec, leftBracket)
		if err != nil {
			return nil, nil, err
		}

		s.prevDecPos = int(s.dec.InputOffset())

		// Sync s.buf with the position in the stream
		s.buf.b = s.buf.b[s.prevDecPos:]
		s.bufOffset = s.prevDecPos
	}

	if !s.dec.More() {
		return nil, nil, s.finish()
	}

	// Decode the next json into obj. It returns an error if there's no comma
	// between this element and the previous one.
	err = s.dec.Decode(&obj)
	if err != nil {
		return nil, nil, errz.Err(err)
	}
	if obj == nil {
		// Decode accepts a null, but a nil obj means end of input to the caller.
		return nil, nil, errz.New("invalid JSON: expected object in array but got: null")
	}
	if err = normalizeObject(obj); err != nil {
		return nil, nil, err
	}

	s.curDecPos = int(s.dec.InputOffset())

	// If the array ends here, check the rest of the input now and not in the
	// next call, because type detection can stop at this object. Leave it to the
	// decoder to find the next token: it reads more input as needed, whereas
	// its buffer can end anywhere, such as before a comma or bracket.
	if !s.dec.More() {
		if err = s.finish(); err != nil {
			return nil, nil, err
		}
	}

	// Only whitespace and a comma can precede the object.
	start := bytes.IndexByte(s.buf.b[s.prevDecPos-s.bufOffset:], '{')
	if start == -1 {
		// Should never happen.
		return nil, nil, errz.New("invalid JSON: expected left-brace '{'")
	}

	chunk = make([]byte, s.curDecPos-s.prevDecPos-start)
	copy(chunk, s.buf.b[s.prevDecPos-s.bufOffset+start:s.curDecPos-s.bufOffset])

	if !stdj.Valid(chunk) {
		// Should never happen; should be able to delete this check
		return nil, nil, errz.Errorf("invalid JSON")
	}

	// If processing a large stream, s.buf.b will grow unbounded.
	// So we snip it down to size and use s.bufOffset to track
	// the nominal size.
	s.buf.b = s.buf.b[s.curDecPos-s.bufOffset:]
	s.bufOffset = s.curDecPos
	s.prevDecPos = s.curDecPos

	s.objCount++
	return obj, chunk, nil
}

// finish consumes the array's closing bracket, and returns an error if it's
// missing, or if anything but whitespace follows it. It has no effect if it
// has already succeeded.
func (s *objectsInArrayScanner) finish() error {
	if s.finished {
		return nil
	}

	err := requireDelimToken(s.dec, rightBracket)
	switch {
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return errz.New("invalid JSON: additional input expected")
	case err != nil:
		return errz.Err(err)
	}

	tok, err := s.dec.Token()
	var syntaxErr *stdj.SyntaxError
	switch {
	case errors.Is(err, io.EOF):
		s.finished = true
		return nil
	case err == nil:
		return errz.Errorf("invalid JSON: unexpected input after closing ']': %s", formatToken(tok))
	case errors.As(err, &syntaxErr):
		return errz.Wrap(err, "invalid JSON: unexpected input after closing ']'")
	default:
		return errz.Err(err)
	}
}

// stickyErrReader returns any error from r, other than io.EOF, for each later
// read too. The JSON decoder drops an error that arrives with the bytes that
// complete a token, and r may not return it again.
type stickyErrReader struct {
	r   io.Reader
	err error
}

// Read implements io.Reader.
func (r *stickyErrReader) Read(p []byte) (int, error) {
	if r.err != nil {
		return 0, r.err
	}
	n, err := r.r.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		r.err = err
	}
	return n, err //nolint:wrapcheck // The scanner wraps it.
}

// buffer is a basic implementation of io.Writer.
type buffer struct {
	b []byte
}

// Write implements io.Writer.
func (b *buffer) Write(p []byte) (n int, err error) {
	b.b = append(b.b, p...)
	return len(p), nil
}

// requireDelimToken invokes dec.Token, returning an error if the
// token is not delim.
func requireDelimToken(dec *stdj.Decoder, delim stdj.Delim) error {
	tok, err := dec.Token()
	if err != nil {
		return err
	}

	if tok != delim {
		return errz.Errorf("expected next token to be delimiter {%s} but got: %s", string(delim), formatToken(tok))
	}

	return nil
}

// formatToken returns a string representation of tok.
func formatToken(tok stdj.Token) string {
	switch v := tok.(type) {
	case string:
		return v
	case stdj.Delim:
		return string(v)
	default:
		return fmt.Sprintf("%v", v)
	}
}
