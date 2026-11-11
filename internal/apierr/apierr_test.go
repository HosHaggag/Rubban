package apierr

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestProblemCarriesStatusThroughWrapping(t *testing.T) {
	p := New("not here", 404)
	if p.Error() != "not here" || p.Status != 404 {
		t.Fatalf("New: %+v", p)
	}
	if b := Bad("nope"); b.Status != 400 {
		t.Fatalf("Bad status %d", b.Status)
	}
	wrapped := fmt.Errorf("listing: %w", p)
	if StatusOf(wrapped) != 404 {
		t.Fatalf("StatusOf wrapped = %d", StatusOf(wrapped))
	}
	if StatusOf(errors.New("plain")) != 500 {
		t.Fatalf("StatusOf plain = %d", StatusOf(errors.New("plain")))
	}
}

func TestShortErrorCapsAt6000Runes(t *testing.T) {
	long := errors.New(strings.Repeat("é", 7000))
	if got := []rune(ShortError(long)); len(got) != 6000 {
		t.Fatalf("len = %d", len(got))
	}
	if ShortError(errors.New("short")) != "short" {
		t.Fatal("short error changed")
	}
}

func TestFirstLine(t *testing.T) {
	if FirstLine("one\ntwo") != "one" || FirstLine("only") != "only" || FirstLine("") != "" {
		t.Fatal("FirstLine")
	}
}
