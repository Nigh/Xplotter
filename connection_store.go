package main

import (
	"bytes"

	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
)

type savedConnection struct {
	Host       string `json:"host"`
	Serial     string `json:"serial"`
	AccessCode string `json:"-"`
}

const maxConnectionFileSize = 4096

func userAppFilePath(name string) (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("locate user config directory: %w", err)
	}
	return filepath.Join(dir, "Xplotter", name), nil
}

func lastConnectionPath() (string, error) {
	return userAppFilePath("last-connection.json")
}

func loadLastConnection() (savedConnection, error) {
	path, err := lastConnectionPath()
	if err != nil {
		return savedConnection{}, err
	}
	return readConnectionFile(path)
}

func saveLastConnection(info savedConnection) error {
	path, err := lastConnectionPath()
	if err != nil {
		return err
	}
	return writeConnectionFile(path, info)
}

func readConnectionFile(path string) (savedConnection, error) {
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return savedConnection{}, nil
	}
	if err != nil {
		return savedConnection{}, fmt.Errorf("open connection settings: %w", err)
	}
	defer file.Close()

	data, err := io.ReadAll(io.LimitReader(file, maxConnectionFileSize+1))
	if err != nil {
		return savedConnection{}, fmt.Errorf("read connection settings: %w", err)
	}
	if len(data) > maxConnectionFileSize {
		return savedConnection{}, errors.New("connection settings exceed size limit")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var stored struct {
		Host       string `json:"host"`
		Serial     string `json:"serial"`
		AccessCode string `json:"access_code"`
		MQTTPin    string `json:"mqtt_pin"`
		FTPPin     string `json:"ftp_pin"`
	}
	if err := decoder.Decode(&stored); err != nil {
		return savedConnection{}, fmt.Errorf("decode connection settings: %w", err)
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return savedConnection{}, errors.New("connection settings contain trailing data")
	}
	accessCode, err := unprotectAccessCode(stored.AccessCode)
	if err != nil {
		return savedConnection{}, fmt.Errorf("decode saved access code: %w", err)
	}
	info := savedConnection{Host: stored.Host, Serial: stored.Serial, AccessCode: accessCode}
	if err := validateSavedConnection(info); err != nil {
		return savedConnection{}, err
	}
	return info, nil
}

func writeConnectionFile(path string, info savedConnection) error {
	if err := validateSavedConnection(info); err != nil {
		return err
	}
	accessCode, err := protectAccessCode(info.AccessCode)
	if err != nil {
		return fmt.Errorf("protect access code: %w", err)
	}
	data, err := json.Marshal(struct {
		Host       string `json:"host"`
		Serial     string `json:"serial"`
		AccessCode string `json:"access_code"`
	}{Host: info.Host, Serial: info.Serial, AccessCode: accessCode})
	if err != nil {
		return fmt.Errorf("encode connection settings: %w", err)
	}
	if len(data) > maxConnectionFileSize {
		return errors.New("connection settings exceed size limit")
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	file, err := os.CreateTemp(dir, ".last-connection-*.tmp")
	if err != nil {
		return fmt.Errorf("create temporary settings file: %w", err)
	}
	temp := file.Name()
	defer os.Remove(temp)
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return fmt.Errorf("protect connection settings: %w", err)
	}
	if _, err := file.Write(data); err != nil {
		_ = file.Close()
		return fmt.Errorf("write connection settings: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return fmt.Errorf("sync connection settings: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("close connection settings: %w", err)
	}
	if err := os.Rename(temp, path); err != nil {
		return fmt.Errorf("replace connection settings: %w", err)
	}
	return nil
}

func validateSavedConnection(info savedConnection) error {
	if net.ParseIP(info.Host) == nil || !serialPattern.MatchString(info.Serial) {
		return errors.New("saved printer address or serial is invalid")
	}

	return nil
}
