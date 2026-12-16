package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/md5"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	pathpkg "path"
	"strings"
	"sync"
	"time"

	"github.com/jlaffaye/ftp"
)

const projectGCodePath = "Metadata/plate_1.gcode"

func buildProject3MF(gcode []byte, estimateSeconds int) (data []byte, md5hex string, err error) {
	if len(gcode) == 0 || estimateSeconds < 0 {
		return nil, "", errors.New("G-code and non-negative estimate are required")
	}

	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	files := []struct {
		name string
		data []byte
	}{
		{projectGCodePath, gcode},
		{"[Content_Types].xml", []byte(`<?xml version="1.0" encoding="UTF-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="gcode" ContentType="application/vnd.bambulab.gcode"/><Default Extension="config" ContentType="application/xml"/></Types>`)},
		{"Metadata/slice_info.config", []byte(fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?><config><plate><metadata key="index" value="1"/><metadata key="gcode_file" value="Metadata/plate_1.gcode"/><metadata key="prediction_estimation_time" value="%d"/></plate></config>`, estimateSeconds))},
	}
	for _, file := range files {
		w, e := zw.Create(file.name)
		if e != nil {
			_ = zw.Close()
			return nil, "", e
		}
		if _, e = w.Write(file.data); e != nil {
			_ = zw.Close()
			return nil, "", e
		}
	}
	if err = zw.Close(); err != nil {
		return nil, "", err
	}
	data = buf.Bytes()
	sum := md5.Sum(data)
	return data, hex.EncodeToString(sum[:]), nil
}

const uploadTimeout = 30 * time.Second

func uploadProject(ctx context.Context, host, accessCode, filename string, data []byte, tlsConfig *tls.Config) error {
	if ctx == nil {
		return errors.New("nil upload context")
	}
	if net.ParseIP(host) == nil || strings.ContainsAny(host, "\r\n/\\") {
		return errors.New("invalid FTP host IP")
	}
	if accessCode == "" || len(data) == 0 {
		return errors.New("FTPS access code and archive are required")
	}
	if filename == "" || filename == "." || filename == ".." || pathpkg.Base(filename) != filename || strings.ContainsAny(filename, "/\\\r\n\x00") {
		return errors.New("invalid upload filename")
	}
	for _, r := range filename {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-') {
			return errors.New("invalid upload filename")
		}
	}
	if tlsConfig == nil {
		return errors.New("TLS configuration required")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	cfg := tlsConfig.Clone()
	if cfg.ServerName == "" {
		cfg.ServerName = host
	}
	return uploadFTPS(ctx, net.JoinHostPort(host, "990"), accessCode, filename, data, cfg)
}

func uploadFTPS(ctx context.Context, address, accessCode, filename string, data []byte, cfg *tls.Config) error {
	ctx, cancel := context.WithTimeout(ctx, uploadTimeout)
	defer cancel()
	var socketsMu sync.Mutex
	var sockets []net.Conn
	socketsClosed := false
	closeSockets := func() {
		socketsMu.Lock()
		defer socketsMu.Unlock()
		if socketsClosed {
			return
		}
		socketsClosed = true
		for _, socket := range sockets {
			_ = socket.Close()
		}
	}
	dialer := &net.Dialer{Timeout: uploadTimeout}
	dial := func(network, address string) (net.Conn, error) {
		socket, err := dialer.DialContext(ctx, network, address)
		if err != nil {
			return nil, err
		}
		socketsMu.Lock()
		if socketsClosed {
			socketsMu.Unlock()
			_ = socket.Close()
			return nil, context.Canceled
		}
		sockets = append(sockets, socket)
		socketsMu.Unlock()
		// Custom dialing bypasses the library's TLS wrapper on both channels.
		// Defer the data handshake until STOR starts the transfer.
		return tls.Client(socket, cfg), nil
	}
	watchDone, watchStopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(watchStopped)
		select {
		case <-ctx.Done():
			closeSockets()
		case <-watchDone:
		}
	}()
	defer func() { close(watchDone); <-watchStopped; closeSockets() }()
	conn, err := ftp.Dial(address, ftp.DialWithTLS(cfg), ftp.DialWithDialFunc(dial), ftp.DialWithShutTimeout(uploadTimeout))
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return fmt.Errorf("connect FTPS %s: %w", address, err)
	}
	if err = conn.Login("bblp", accessCode); err != nil {
		return fmt.Errorf("FTPS login: %w", err)
	}
	if err = conn.Type(ftp.TransferTypeBinary); err != nil {
		return fmt.Errorf("set binary transfer: %w", err)
	}
	if err = conn.Stor(filename, bytes.NewReader(data)); err != nil {
		return fmt.Errorf("upload result uncertain: %w", err)
	}
	if err = ctx.Err(); err != nil {
		return fmt.Errorf("upload result uncertain: %w", err)
	}
	if err = conn.Quit(); err != nil {
		return fmt.Errorf("upload complete but FTPS close failed: %w", err)
	}
	return nil
}
