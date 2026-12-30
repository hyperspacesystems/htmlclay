//go:build darwin && !cgo

package htmlfileapps

import (
	"errors"
	"net"
)

var errNoCodeSigning = errors.New("htmlfileapps: this build has no code signing calls")

func CDHash(string) (string, error)     { return "", errNoCodeSigning }
func TeamID(string) (string, error)     { return "", errNoCodeSigning }
func VerifyPeer(net.Conn, string) error { return errNoCodeSigning }
