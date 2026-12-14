// Package apierr is the error type the HTTP API answers with, and the small helpers that shape
// error text for it. It has no dependencies inside Rubban, so any package can return a Problem.
package apierr

import (
	"errors"
	"strings"
)

// Problem is an error that carries the HTTP status the API answers with.
type Problem struct {
	Status int
	Msg    string
	// Code names a failure the UI can act on ("credentials"); Plugin is the exec plugin behind it.
	Code   string
	Plugin string
	// Context is the kubeconfig context whose credentials failed, so the UI signs in to that one
	// (a request can touch two, as Compare does).
	Context string
}

func (p *Problem) Error() string { return p.Msg }

// New is a Problem with the given message and HTTP status.
func New(msg string, status int) *Problem { return &Problem{Status: status, Msg: msg} }

// Bad is a 400 Problem.
func Bad(msg string) *Problem { return New(msg, 400) }

// StatusOf returns the HTTP status for any error: a Problem's own status, otherwise 500.
func StatusOf(err error) int {
	var p *Problem
	if errors.As(err, &p) {
		return p.Status
	}
	return 500
}

// ShortError is the error text capped at 6000 characters, which is what the API reports.
func ShortError(err error) string {
	msg := err.Error()
	if r := []rune(msg); len(r) > 6000 {
		msg = string(r[:6000])
	}
	return msg
}

// FirstLine keeps the text up to the first newline.
func FirstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
