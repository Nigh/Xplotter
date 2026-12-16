//go:build !windows

package main

import (
	"errors"
	"strings"
)

func protectAccessCode(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	return "plain:" + value, nil
}

func unprotectAccessCode(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	plain, ok := strings.CutPrefix(value, "plain:")
	if !ok {
		return "", errors.New("saved access code cannot be unprotected on this platform")
	}
	return plain, nil
}
