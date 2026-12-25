package apiclient

import (
	"errors"
	"fmt"
	"net/http"
	"testing"

	metorial "github.com/metorial/metorial-go/v1"
)

func TestNextAfter(t *testing.T) {
	for _, tt := range []struct {
		name string
		page Page[string]
		want string
		fail bool
	}{
		{"final page", Page[string]{Items: []string{"a", "b"}}, "", false},
		{"explicit cursor", Page[string]{Items: []string{"a"}, Pagination: Pagination{HasMoreAfter: true, After: "cursor"}}, "cursor", false},
		{"last item fallback", Page[string]{Items: []string{"a", "b"}, Pagination: Pagination{HasMoreAfter: true}}, "b", false},
		{"missing cursor", Page[string]{Pagination: Pagination{HasMoreAfter: true}}, "", true},
		{"repeated cursor", Page[string]{Pagination: Pagination{HasMoreAfter: true, After: "previous"}}, "", true},
		{"repeated last item", Page[string]{Items: []string{"previous"}, Pagination: Pagination{HasMoreAfter: true}}, "", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := tt.page.NextAfter("previous", func(item string) string { return item })
			if got != tt.want || (err != nil) != tt.fail {
				t.Fatalf("NextAfter() = %q, %v", got, err)
			}
		})
	}
}

func TestAPIErrorClassification(t *testing.T) {
	err := fmt.Errorf("update: %w", &metorial.Error{Code: "conflict", StatusCode: http.StatusConflict})
	if !IsAPIError(err) || !IsStatus(err, http.StatusConflict) || !HasErrorCode(err, "conflict") || HasErrorCode(err, "other") {
		t.Fatal("expected a wrapped conflict from the API")
	}

	err = errors.New("conflict")
	if IsAPIError(err) || IsStatus(err, http.StatusConflict) || HasErrorCode(err, "conflict") {
		t.Fatal("a plain error should not match an API error")
	}
}
