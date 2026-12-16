//go:build windows

package main

import (
	"encoding/base64"
	"errors"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

func protectAccessCode(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	input := windows.DataBlob{Size: uint32(len(value)), Data: unsafe.StringData(value)}
	var output windows.DataBlob
	if err := windows.CryptProtectData(&input, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &output); err != nil {
		return "", err
	}
	defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(output.Data))))
	return "dpapi:" + base64.StdEncoding.EncodeToString(unsafe.Slice(output.Data, int(output.Size))), nil
}

func unprotectAccessCode(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	encoded, ok := strings.CutPrefix(value, "dpapi:")
	if !ok {
		return "", errors.New("saved access code is not DPAPI protected")
	}
	data, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", err
	}
	input := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	var output windows.DataBlob
	if err := windows.CryptUnprotectData(&input, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &output); err != nil {
		return "", err
	}
	defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(output.Data))))
	return string(unsafe.Slice(output.Data, int(output.Size))), nil
}
