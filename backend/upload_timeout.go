package main

import (
	"errors"
	"io"
	"net/http"
	"time"
)

// Refresh the deadline per read: large uploads may take hours, but a stalled
// request must release the single browser reception slot.
type idleUploadReader struct {
	body       io.Reader
	controller *http.ResponseController
	timeout    time.Duration
}

func (r *idleUploadReader) Read(p []byte) (int, error) {
	if err := r.controller.SetReadDeadline(time.Now().Add(r.timeout)); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return 0, err
	}
	return r.body.Read(p)
}
