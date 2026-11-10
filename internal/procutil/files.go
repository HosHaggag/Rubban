// Package procutil starts and stops child processes the same way on every platform, and writes
// the files those processes and the server share without leaving half-written ones behind.
package procutil

import (
	"crypto/rand"
	"encoding/hex"
	"os"
)

// RandomHex is n random bytes as hex.
func RandomHex(n int) string {
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	return hex.EncodeToString(buf)
}

// WriteFileAtomic writes data to path through an exclusively created temporary file and a rename.
// tmpBytes is the number of random bytes in the temporary name.
func WriteFileAtomic(path string, data []byte, mode os.FileMode, tmpBytes int) error {
	tmp := path + "." + RandomHex(tmpBytes) + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}
