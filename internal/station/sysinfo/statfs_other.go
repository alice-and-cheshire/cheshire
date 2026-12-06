//go:build !unix

package sysinfo

import "errors"

func systemStatfs(string) (uint64, uint64, error) { return 0, 0, errors.New("statfs unsupported") }
