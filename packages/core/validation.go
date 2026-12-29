package core

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// ValidateNewEvent checks untrusted new events, not historical records.
func ValidateNewEvent(event *Event) error {
	if event == nil {
		return fmt.Errorf("%w: event is nil", ErrInvalidEvent)
	}
	if event.IsSystemEvent() {
		return ErrSystemEventNotAllowed
	}
	if strings.TrimSpace(event.Source) == "" || len(event.Source) > 1024 || strings.TrimSpace(event.Type) == "" || len(event.Type) > 1024 {
		return fmt.Errorf("%w: source and type must contain 1 to 1024 bytes", ErrInvalidEvent)
	}
	if !strings.HasPrefix(event.Subject, "/") || strings.TrimSpace(event.Subject) != event.Subject || len(event.Subject) > 4096 || strings.Count(event.Subject, "/") > 64 {
		return fmt.Errorf("%w: subject must start with /, have no surrounding whitespace, and fit in 4096 bytes and 64 segments", ErrInvalidEvent)
	}
	// JSON encoding can replace invalid UTF-8 with U+FFFD. Reject it before
	// hashing and indexing so persisted strings match the original values.
	// Raw JSON payloads must also be valid UTF-8.
	if !utf8.ValidString(event.Source) || !utf8.ValidString(event.Subject) || !utf8.ValidString(event.Type) || !utf8.Valid(event.Data) {
		return fmt.Errorf("%w: source, subject, type and data must be valid UTF-8", ErrInvalidEvent)
	}
	if event.Tags != "" {
		if _, err := NormalizeTags(event.Tags); err != nil {
			return err
		}
	}
	if len(event.Source)+len(event.Subject)+len(event.Type)+len(event.Data)+len(event.Tags)+500 > 64*1024 || !json.Valid(event.Data) {
		return fmt.Errorf("%w: invalid JSON or event exceeds 64 KiB", ErrInvalidEvent)
	}
	if event.ReferenceDataKey != "" && event.ReferenceDataKey != ReferenceDataPending {
		return fmt.Errorf("%w: reference keys are assigned by storage", ErrInvalidEvent)
	}
	return nil
}
