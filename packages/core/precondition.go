package core

import (
	"encoding/json"
	"fmt"
)

// Precondition types understood by commits.
const (
	// PreconditionIsSubjectNew requires that neither the subject nor any of
	// its descendants has events. Payload: {"subject": "/user/1"}.
	PreconditionIsSubjectNew = "isSubjectNew"

	// PreconditionIsSubjectExisting requires that the subject or one of its
	// descendants has events. Payload: {"subject": "/user/1"}.
	PreconditionIsSubjectExisting = "isSubjectExisting"

	// PreconditionIsQueryResultTrue requires that a GenesisDB Query Language
	// (GDBQL) query evaluates to true. Payload: {"query": "..."}.
	PreconditionIsQueryResultTrue = "isQueryResultTrue"

	// PreconditionHasTags requires that at least one published event carries
	// every listed tag. Payload: {"tags": ["course:2", "student:17"]}.
	PreconditionHasTags = "hasTags"
)

// A second assignment would silently replace the first guard. Let encoding/json
// handle escaped and case-insensitive property names before checking this.
type guardTags []string

func (tags *guardTags) UnmarshalJSON(data []byte) error {
	if *tags != nil {
		return fmt.Errorf("repeated tags property")
	}
	tokens, err := decodeTagArray(data)
	if err != nil {
		return err
	}
	*tags = tokens
	return nil
}

// DecodeHasTagsPayload parses the payload of a hasTags precondition: a
// native nonempty array of distinct valid tags. It returns the tags in ASCII
// order or an error wrapping ErrInvalidPrecondition.
func DecodeHasTagsPayload(payload json.RawMessage) ([]string, error) {
	var decoded struct {
		Tags guardTags `json:"tags"`
	}
	if err := json.Unmarshal(payload, &decoded); err != nil || decoded.Tags == nil {
		return nil, NewInvalidPreconditionError("invalid hasTags payload: expected {\"tags\": [\"...\"]}")
	}
	return decoded.Tags, nil
}

// Precondition is checked atomically with a commit. If it fails, nothing is
// written.
type Precondition struct {
	Type    string          `json:"type"`
	Payload json.RawMessage `json:"payload"`
}

// invalidPreconditionError is a malformed precondition. Its message is
// unchanged from earlier releases, it only adds errors.Is support for
// ErrInvalidPrecondition.
type invalidPreconditionError struct{ message string }

func (e *invalidPreconditionError) Error() string        { return e.message }
func (e *invalidPreconditionError) Is(target error) bool { return target == ErrInvalidPrecondition }

// NewInvalidPreconditionError returns an error with the formatted message
// that matches ErrInvalidPrecondition.
func NewInvalidPreconditionError(format string, arguments ...any) error {
	return &invalidPreconditionError{message: fmt.Sprintf(format, arguments...)}
}

// PreconditionFailedError reports a precondition that did not hold. Its JSON
// form is returned to HTTP clients unchanged.
type PreconditionFailedError struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

func (e *PreconditionFailedError) Error() string {
	return fmt.Sprintf("precondition error (%s): %s", e.Type, e.Message)
}
