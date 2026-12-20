package main

import (
	"path/filepath"
	"testing"

	"github.com/shinyaoguri/pochi/internal/service"
)

func TestDisplayEnrollment(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "pending")
	existing := service.DisplayUserState{Record: service.Record{"RealName": {"pochi display"}, "UniqueID": {"502"}, "RecordName": {"pochi-display"}}}
	if _, err := displayEnrollment(marker, existing); err == nil {
		t.Fatal("existing user")
	}
	name, err := displayEnrollment(marker, service.DisplayUserState{})
	if err != nil || len(name) != 22 {
		t.Fatal(name, err)
	}
	if next, err := displayEnrollment(marker, service.DisplayUserState{}); err != nil || next != name {
		t.Fatal("resume")
	}
	if _, err := displayEnrollment(marker, existing); err == nil {
		t.Fatal("different full name")
	}
	existing.Record["RealName"] = []string{name}
	existing.Admin = true
	if _, err := displayEnrollment(marker, existing); err == nil {
		t.Fatal("admin")
	}
	existing.Admin = false
	if got, err := displayEnrollment(marker, existing); err != nil || got != "" {
		t.Fatal(got, err)
	}
	existing.Record["Comment"] = []string{"other"}
	if _, err := displayEnrollment(marker, existing); err == nil {
		t.Fatal("unrelated comment")
	}
}
