package main

import (
	"bufio"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func TestStalledUploadReleasesReceptionSlot(t *testing.T) {
	s := mutationServer(t, func(*http.Request) (*http.Response, error) {
		t.Error("unexpected upstream call")
		return nil, fmt.Errorf("unexpected")
	})
	s.uploadIdleTimeout = 40 * time.Millisecond
	server := httptest.NewServer(http.HandlerFunc(s.serve))
	defer server.Close()
	c, err := net.Dial("tcp", strings.TrimPrefix(server.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(3 * time.Second))
	fmt.Fprintf(c, "POST /api/v1/files/upload?name=stalled HTTP/1.1\r\nHost: localhost\r\nX-QuarkDrive-Request: 1\r\nContent-Length: 100\r\n\r\nx")
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 400 {
		t.Fatal(resp.StatusCode)
	}
	if !s.quark.uploadMu.TryLock() {
		t.Fatal("reception slot still locked")
	}
	s.quark.uploadMu.Unlock()
	entries, err := os.ReadDir(uploadCacheDir(s.store))
	if err != nil || len(entries) != 0 {
		t.Fatal("temporary file leaked", err)
	}
	if len(s.store.snapshot().Tasks) != 0 {
		t.Fatal("partial upload became a task")
	}
}
