//go:build !windows

package main

import "errors"

func protect([]byte, bool) ([]byte, error) { return nil, errors.New("Windows required") }
