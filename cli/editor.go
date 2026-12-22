package cli

import "sync/atomic"

// editorEnvs are the envars that name the user's editor, in order.
var editorEnvs = []string{"SQ_EDITOR", "EDITOR"}

// editorsRunning counts the user's editors that sq is running.
var editorsRunning atomic.Int32

// EditorRunning returns true while sq is running the user's editor, as for
// "sq config edit" or the theme browser's e key. The editor has the
// terminal then, and an interrupt (Ctrl-C) from it is the editor's: the
// editor receives it too, and decides what to do, as with git. main's
// interrupt handler ignores an interrupt while this is true.
func EditorRunning() bool {
	return editorsRunning.Load() > 0
}

// runEditor runs launch, which runs the user's editor, with EditorRunning
// true until it returns.
func runEditor(launch func() error) error {
	editorsRunning.Add(1)
	defer editorsRunning.Add(-1)
	return launch()
}
