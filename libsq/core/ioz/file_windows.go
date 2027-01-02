package ioz

import "os"

func writeFilePrivate(fp string, data []byte) error {
	return os.WriteFile(fp, data, RWPerms)
}

func writeFileNoFlush(fp string, data []byte, mode os.FileMode) error {
	return os.WriteFile(fp, data, mode)
}
