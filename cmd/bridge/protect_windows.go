package main

import (
	"golang.org/x/sys/windows"
	"unsafe"
)

func protect(data []byte, decrypt bool) ([]byte, error) {
	input := windows.DataBlob{Size: uint32(len(data)), Data: unsafe.SliceData(data)}
	var result windows.DataBlob
	var err error
	if decrypt {
		err = windows.CryptUnprotectData(&input, nil, nil, 0, nil, 1, &result)
	} else {
		err = windows.CryptProtectData(&input, nil, nil, 0, nil, 1, &result)
	}
	if err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(result.Data)))
	return append([]byte(nil), unsafe.Slice(result.Data, result.Size)...), nil
}
