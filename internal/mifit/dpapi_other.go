//go:build !windows

package mifit

import "errors"

func dpapiProtect(plain []byte) ([]byte, error) {
	return nil, errors.New("dpapi unsupported on this platform")
}

func dpapiUnprotect(cipherBytes []byte) ([]byte, error) {
	return nil, errors.New("dpapi unsupported on this platform")
}
