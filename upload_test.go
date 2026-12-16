package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"crypto/tls"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBuildProject3MF(t *testing.T) {
	gcode := []byte("G90\nG1 X1\n")
	data, checksum, err := buildProject3MF(gcode, 42)
	if err != nil {
		t.Fatal(err)
	}
	sum := md5.Sum(data)
	if got := hex.EncodeToString(sum[:]); checksum != got {
		t.Fatalf("MD5 = %q, want %q", checksum, got)
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"Metadata/plate_1.gcode":     string(gcode),
		"[Content_Types].xml":        `<?xml version="1.0" encoding="UTF-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="gcode" ContentType="application/vnd.bambulab.gcode"/><Default Extension="config" ContentType="application/xml"/></Types>`,
		"Metadata/slice_info.config": `<?xml version="1.0" encoding="UTF-8"?><config><plate><metadata key="index" value="1"/><metadata key="gcode_file" value="Metadata/plate_1.gcode"/><metadata key="prediction_estimation_time" value="42"/></plate></config>`,
	}
	if len(zr.File) != len(want) {
		t.Fatalf("entries = %d, want %d", len(zr.File), len(want))
	}
	for _, f := range zr.File {
		expected, ok := want[f.Name]
		if !ok {
			t.Errorf("unexpected entry %q", f.Name)
			continue
		}
		r, e := f.Open()
		if e != nil {
			t.Fatal(e)
		}
		content, e := io.ReadAll(r)
		_ = r.Close()
		if e != nil {
			t.Fatal(e)
		}
		if string(content) != expected {
			t.Errorf("%s = %q, want %q", f.Name, content, expected)
		}
	}
}

func TestUploadProjectRejectsInvalidNamesAndTLS(t *testing.T) {
	cfg := &tls.Config{InsecureSkipVerify: true}
	for _, name := range []string{"", "../escape", `a\\b`, "a\r\nSTOR evil"} {
		if err := uploadProject(context.Background(), "127.0.0.1", "code", name, []byte("archive"), cfg); err == nil {
			t.Errorf("accepted filename %q", name)
		}
	}
	if err := uploadProject(context.Background(), "127.0.0.1", "code", "valid.gcode.3mf", []byte("archive"), nil); err == nil || err.Error() != "TLS configuration required" {
		t.Fatalf("nil TLS config error = %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := uploadProject(ctx, "127.0.0.1", "code", "valid.gcode.3mf", []byte("archive"), cfg); err == nil || err.Error() != "context canceled" {
		t.Fatalf("unverified TLS config was rejected before context cancellation: %v", err)
	}
}

func TestImplicitFTPSBeforeGreeting(t *testing.T) {
	certs := httptest.NewTLSServer(nil)
	defer certs.Close()
	listener, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{Certificates: certs.TLS.Certificates})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		deadline, _ := ctx.Deadline()
		conn.SetDeadline(deadline)
		io.WriteString(conn, "220 Ready\r\n")
		line, err := bufio.NewReader(conn).ReadString('\n')
		if err == nil && line == "USER bblp\r\n" {
			io.WriteString(conn, "530 Test login denied\r\n")
		}
	}()
	cfg := &tls.Config{RootCAs: certs.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs, ServerName: "127.0.0.1"}
	err = uploadFTPS(ctx, listener.Addr().String(), "code", "plot.3mf", []byte("data"), cfg)
	if err == nil || !strings.Contains(err.Error(), "FTPS login: Test login denied") {
		t.Fatalf("expected login over TLS, got %v", err)
	}
}

func TestUploadProjectReportsFTPSFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	err := uploadProject(ctx, "127.0.0.1", "code", "valid.gcode.3mf", []byte("archive"), &tls.Config{ServerName: "localhost"})
	if err == nil {
		t.Fatal("expected FTPS connection failure")
	}
}
