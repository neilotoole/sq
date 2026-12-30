package ioz

import "os"

func writeFilePrivate(fp string, data []byte) error {
	return os.WriteFile(fp, data, RWPerms)
}
