package apply

import (
	"errors"
	"testing"
	"time"

	resiam "github.com/Dynatrace/dtctl/internal/resources/iam"
)

func TestUserLabel(t *testing.T) {
	const id = "028cf9fb-0fbb-4513-88c6-149369d7f444"
	tests := []struct {
		name       string
		id         string
		user       *resiam.User
		err        error
		want       string
		wantLookup bool
	}{
		{name: "found", id: id, user: &resiam.User{UID: id, Name: "Jane", Surname: "Doe"}, want: "Jane Doe (028cf9fb)", wantLookup: true},
		{name: "found without a name", id: id, user: &resiam.User{UID: id, Email: "jane@example.com"}, want: "jane@example.com (028cf9fb)", wantLookup: true},
		{name: "lookup fails", id: id, err: errors.New("403 forbidden"), want: id, wantLookup: true},
		{name: "not a user id", id: "user-b", want: "user-b"},
		{name: "no id", id: "", want: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			looked := false
			got := UserLabel(tt.id, func(string) (*resiam.User, error) {
				looked = true
				return tt.user, tt.err
			})
			if got != tt.want || looked != tt.wantLookup {
				t.Errorf("UserLabel() = %q (looked up: %v), want %q (looked up: %v)", got, looked, tt.want, tt.wantLookup)
			}
		})
	}
	if got := UserLabel(id, nil); got != id {
		t.Errorf("UserLabel() without a lookup = %q, want the id", got)
	}
}

func TestLastModified(t *testing.T) {
	at := time.Date(2026, 10, 20, 10, 2, 0, 0, time.UTC)
	name := func(id string) string { return "Jane Doe (" + id + ")" }
	tests := []struct {
		name     string
		by       string
		at       time.Time
		nameUser func(string) string
		want     string
	}{
		{"named, with time", "u-1", at, name, ", last modified by Jane Doe (u-1) at 2026-10-20T10:02:00Z"},
		{"named, no time", "u-1", time.Time{}, name, ", last modified by Jane Doe (u-1)"},
		{"no names", "u-1", at, nil, ", last modified by u-1 at 2026-10-20T10:02:00Z"},
		{"nobody", "", at, name, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := LastModified(tt.by, tt.at, tt.nameUser); got != tt.want {
				t.Errorf("LastModified() = %q, want %q", got, tt.want)
			}
		})
	}
}
