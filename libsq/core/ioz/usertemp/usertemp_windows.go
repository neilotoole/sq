package usertemp

func dirName() string {
	return "sq"
}

// secure is a no-op: the system temp dir is the user's own on Windows.
func secure(string, int) error {
	return nil
}
