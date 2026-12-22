//go:build !unix || aix

package files

import "os"

func prepareStdin(f *os.File) (*os.File, func() error, error) {
	return f, f.Close, nil
}
