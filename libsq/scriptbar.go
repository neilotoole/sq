package libsq

import (
	"context"
	"io"
	"sync/atomic"

	"github.com/neilotoole/sq/libsq/core/progress"
)

// scriptBar is the progress bar of a script. If the size of the script is known,
// the bar shows how much of it has run, in bytes and as a percentage. Otherwise,
// it shows the number of statements.
type scriptBar struct {
	progress.Bar

	// size is ScriptOpts.Size.
	size int64

	// offset is how far into the script the bar is. A database driver can still
	// read the data of a COPY in another goroutine after an error.
	offset atomic.Int64
}

func newScriptBar(ctx context.Context, size int64) *scriptBar {
	const msg = "Execute script"
	prog := progress.FromContext(ctx)
	if size <= 0 {
		return &scriptBar{Bar: prog.NewUnitCounter(msg, "stmt")}
	}
	// The bar doesn't move during a statement, but the timer does.
	return &scriptBar{Bar: prog.NewByteCounter(msg, size, progress.OptTimer), size: size}
}

// stmtDone is called when a statement completes. Arg offset is where it ends in
// the script.
func (b *scriptBar) stmtDone(offset int64) {
	if b.size <= 0 {
		b.Incr(1)
		return
	}
	b.Incr(int(offset - b.offset.Swap(offset)))
}

// copyReader returns a reader of data, the CopyData of a statement, that also
// advances the bar.
func (b *scriptBar) copyReader(data io.Reader) io.Reader {
	if b.size <= 0 {
		return data
	}
	return copyDataReader{data: data, bar: b}
}

// copyDataReader is the io.Reader returned by scriptBar.copyReader.
type copyDataReader struct {
	data io.Reader
	bar  *scriptBar
}

// Read implements io.Reader.
func (r copyDataReader) Read(p []byte) (n int, err error) {
	n, err = r.data.Read(p)
	r.bar.offset.Add(int64(n))
	r.bar.Incr(n)
	return n, err
}
