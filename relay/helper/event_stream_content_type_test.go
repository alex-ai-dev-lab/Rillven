package helper

import "testing"

func TestIsEventStreamContentType(t *testing.T) {
	tests := []struct {
		contentType string
		want        bool
	}{
		{"text/event-stream", true},
		{"Text/Event-Stream; Charset=UTF-8", true},
		{" text/event-stream ; charset=\"utf-8\" ", true},
		{"text/event-stream-extra", false},
		{"application/json; name=\"text/event-stream\"", false},
		{"text/event-stream, application/json", false},
		{"text/event-stream; charset", false},
		{"", false},
	}
	for _, test := range tests {
		t.Run(test.contentType, func(t *testing.T) {
			if got := IsEventStreamContentType(test.contentType); got != test.want {
				t.Fatalf("IsEventStreamContentType(%q) = %t, want %t", test.contentType, got, test.want)
			}
		})
	}
}
