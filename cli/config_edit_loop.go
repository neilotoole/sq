package cli

import (
	"bytes"
	"context"
	"os"
	"strings"

	"github.com/neilotoole/shelleditor"

	"github.com/neilotoole/sq/cli/config"
	"github.com/neilotoole/sq/cli/run"
	"github.com/neilotoole/sq/libsq/core/errz"
	"github.com/neilotoole/sq/libsq/core/lg"
	"github.com/neilotoole/sq/libsq/core/lg/lga"
	"github.com/neilotoole/sq/libsq/core/termz"
)

// configEditIsTerminal is a seam for testing.
var configEditIsTerminal = termz.IsTerminal

// configEdit is an edit of config text in the user's editor.
type configEdit struct {
	// apply validates the edited text, and applies it to the config in memory.
	// If it returns an error, it must leave the config as it was, because
	// it's called again with the text of the next try.
	apply func(after []byte) error

	// desc starts the error messages, as in "edit config @sakila".
	desc string

	// fname starts the name of the temporary file.
	fname string

	// before is the text that the editor opens with.
	before []byte
}

// configEditMaxOpens is the number of times that sq config edit opens the
// editor for one edit. The limit is for an editor that's a script, which could
// make a new mistake each time without end.
const configEditMaxOpens = 10

// run opens the editor, applies the edited text, and saves the config. If
// the text isn't valid and stdin is a terminal, run opens the editor again
// with the user's text and the error in a comment at the top, until the text
// is valid, the user closes the reopened file unchanged, or the editor has
// opened configEditMaxOpens times. If stdin isn't a terminal, there's probably
// no user to fix the text, so run doesn't reopen it.
//
// If the edit fails, the temporary file is kept, and the error has its path,
// so that the user's changes aren't lost. The file is deleted if the edit is
// saved, or if there are no changes.
func (e configEdit) run(ctx context.Context, ru *run.Run) error {
	log := lg.FromContext(ctx)

	path, err := e.writeTemp(e.before)
	if err != nil {
		return errz.Wrap(err, e.desc)
	}
	keep := false
	remove := func() {
		removeErr := os.Remove(path) //nolint:gosec // path is from writeTemp
		lg.WarnIfError(log, "Delete editor temp file", errz.Err(removeErr))
	}
	defer func() {
		if !keep {
			remove()
		}
	}()

	// fail keeps the file, and returns err with its path. The editor may have
	// replaced the file with one that other users can read.
	fail := func(err error) error {
		keep = true
		chmodErr := os.Chmod(path, 0o600) //nolint:gosec // path is from writeTemp
		lg.WarnIfError(log, "Set permissions of editor temp file", errz.Err(chmodErr))
		return errz.WrapHuman(err, e.desc+": not saved: edited text is in "+path)
	}

	ed := shelleditor.NewDefaultEditor(editorEnvs...)
	opened, notice := e.before, ""
	for opens := 1; ; opens++ {
		launchErr := ed.Launch(path)
		var after []byte
		if after, err = os.ReadFile(path); err != nil { //nolint:gosec // path is from writeTemp
			if launchErr != nil {
				err = launchErr
			}
			if _, statErr := os.Stat(path); statErr == nil { //nolint:gosec // path is from writeTemp
				return fail(err)
			}
			// The editor deleted the file.
			keep = true
			if notice != "" {
				if newPath, writeErr := e.writeTemp(opened); writeErr == nil {
					path = newPath
					return fail(err)
				}
			}
			return errz.Wrap(err, e.desc)
		}

		after = normalizeEditedText(after)
		text := bytes.Replace(after, []byte(notice), nil, 1)
		changed := !bytes.Equal(configEditBody(e.before), configEditBody(text))
		switch {
		case launchErr != nil && changed:
			return fail(launchErr)
		case launchErr != nil:
			return errz.Wrap(launchErr, e.desc)
		case !changed:
			log.Debug("Edit config: no changes made")
			return nil
		}

		// Apply the text with the notice, so that a line number in an error
		// is that of the file.
		if err = e.apply(after); err == nil {
			break
		}

		if !configEditIsTerminal(ru.Stdin) || opens == configEditMaxOpens ||
			(notice != "" && bytes.Equal(after, opened)) {
			return fail(err)
		}
		log.Debug("Edit config: invalid, reopening editor", lga.Err, err)
		opened, notice = e.addNotice(text, err)

		// Write the text to a new file, and only then delete the old one, so
		// that a failure to write it can't lose the user's text.
		newPath, writeErr := e.writeTemp(opened)
		if writeErr != nil {
			return fail(errz.Combine(err, writeErr))
		}
		remove()
		path = newPath
	}

	// TODO: if --verbose, show diff
	if err = ru.ConfigStore.Save(ctx, ru.Config); err != nil {
		return fail(err)
	}

	log.Debug("Edit config: changes saved", lga.Path, ru.ConfigStore.Location())
	return nil
}

// writeTemp writes text to a new temporary file, and returns its path. Only
// the user can read the file, because the text can have a source's password.
// If it returns an error, there's no file.
func (e configEdit) writeTemp(text []byte) (path string, err error) {
	f, err := os.CreateTemp("", e.fname+"*.yml")
	if err != nil {
		return "", errz.Err(err)
	}

	_, err = f.Write(text)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", errz.Err(err)
	}
	return f.Name(), nil
}

// normalizeEditedText returns text, as saved by an editor, without a leading
// byte order mark, which the YAML decoder would read as part of the first
// line, and with each line ending as a newline.
func normalizeEditedText(text []byte) []byte {
	text = bytes.TrimPrefix(text, []byte("\uFEFF"))
	return bytes.ReplaceAll(text, []byte("\r\n"), []byte("\n"))
}

// addNotice returns text with a comment about err, the error from applying
// text, and the comment itself. The comment goes after the schema directive,
// which editors look for on the first line.
//
// The comment moves the lines below it, so a line number in err would be
// wrong. Thus addNotice applies the text again with the comment in place, to
// get the error with the right line number.
func (e configEdit) addNotice(text []byte, err error) (withNotice []byte, notice string) {
	body := configEditBody(text)
	directive := string(text[:len(text)-len(body)])

	// The second pass has the right line number, unless the comment's own
	// length changes, which the third is for.
	for range 3 {
		prev := notice
		notice = configEditNotice(err)
		withNotice = []byte(directive + notice + string(body))
		if notice == prev {
			break
		}
		if err2 := e.apply(withNotice); err2 != nil {
			err = err2
		}
	}
	return withNotice, notice
}

// configEditNotice returns the comment about err for the reopened file.
func configEditNotice(err error) string {
	msg := strings.ReplaceAll(strings.TrimSpace(err.Error()), "\r", "")
	return "# NOT SAVED: " + strings.ReplaceAll(msg, "\n", "\n# ") +
		"\n# Fix the problem and save, or close this file unchanged to stop.\n#\n"
}

// configEditBody skips the schema directive when checking for a config change.
func configEditBody(text []byte) []byte {
	if bytes.HasPrefix(text, []byte(config.SchemaDirectivePrefix)) {
		_, text, _ = bytes.Cut(text, []byte("\n"))
	}
	return text
}
