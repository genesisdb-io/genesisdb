package core

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"sort"
)

// Event tags are opaque tokens that index an event independently of its
// subject, for example "course:2" and "student:17" on one enrollment. On the
// wire and on disk they form the optional CloudEvents String extension
// "tags", whose value is a compact JSON array of the tokens in ASCII order.
// CloudEvents has no list attribute type, hence the encoded string.

// TaggedHashVersion is the hash version of tagged events. It binds the
// canonical tags in addition to everything version 3 binds. Untagged events
// keep CurrentHashVersion, so their hashes and signatures are unchanged.
const TaggedHashVersion = 4

// Tag limits. A token is at most MaxTagTokenBytes long and an event carries
// at most MaxTagsPerEvent tokens.
const (
	MaxTagTokenBytes = 256
	MaxTagsPerEvent  = 64
)

// TagShardCount is the number of tag index shards. TagShardNumber selects
// the shard of a token. Both are part of the index format.
const TagShardCount = 256

// TagShardNumber routes a tag token to its index shard: SHA-256(token)[0].
func TagShardNumber(token string) int {
	sum := sha256.Sum256([]byte(token))
	return int(sum[0]) % TagShardCount
}

// ValidateTagToken checks one token against [A-Za-z0-9][A-Za-z0-9._:/-]*.
func ValidateTagToken(token string) error {
	if token == "" {
		return fmt.Errorf("%w: tag must not be empty", ErrInvalidEvent)
	}
	if len(token) > MaxTagTokenBytes {
		return fmt.Errorf("%w: tag exceeds %d bytes", ErrInvalidEvent, MaxTagTokenBytes)
	}
	for position := 0; position < len(token); position++ {
		character := token[position]
		isAlphanumeric := (character >= 'a' && character <= 'z') || (character >= 'A' && character <= 'Z') || (character >= '0' && character <= '9')
		if isAlphanumeric {
			continue
		}
		if position > 0 && (character == '.' || character == '_' || character == ':' || character == '/' || character == '-') {
			continue
		}
		return fmt.Errorf("%w: tag %q must match [A-Za-z0-9][A-Za-z0-9._:/-]*", ErrInvalidEvent, token)
	}
	return nil
}

// CanonicalTags validates a nonempty list of distinct tokens and returns its
// canonical encoding: the tokens in ASCII order as compact JSON array.
// Duplicates are rejected, not merged.
func CanonicalTags(tokens []string) (string, error) {
	if len(tokens) == 0 {
		return "", fmt.Errorf("%w: tags must contain at least one tag", ErrInvalidEvent)
	}
	if len(tokens) > MaxTagsPerEvent {
		return "", fmt.Errorf("%w: at most %d tags are allowed", ErrInvalidEvent, MaxTagsPerEvent)
	}
	sorted := append([]string(nil), tokens...)
	sort.Strings(sorted)
	for position, token := range sorted {
		if err := ValidateTagToken(token); err != nil {
			return "", err
		}
		if position > 0 && sorted[position-1] == token {
			return "", fmt.Errorf("%w: duplicate tag %q", ErrInvalidEvent, token)
		}
	}
	encoded, err := json.Marshal(sorted)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

// DecodeTags parses the CloudEvents string value of the tags extension: a
// JSON array of tokens. null, an empty array, non-string items, duplicates
// and invalid tokens are rejected. The tokens are returned in ASCII order.
func DecodeTags(text string) ([]string, error) {
	var raw []json.RawMessage
	if err := json.Unmarshal([]byte(text), &raw); err != nil || raw == nil {
		return nil, fmt.Errorf("%w: tags must be a string containing a JSON array of tags", ErrInvalidEvent)
	}
	tokens := make([]string, 0, len(raw))
	for _, item := range raw {
		var token string
		if len(item) == 0 || item[0] != '"' || json.Unmarshal(item, &token) != nil {
			return nil, fmt.Errorf("%w: every tag must be a string", ErrInvalidEvent)
		}
		tokens = append(tokens, token)
	}
	if _, err := CanonicalTags(tokens); err != nil {
		return nil, err
	}
	sort.Strings(tokens)
	return tokens, nil
}

// NormalizeTags returns the canonical encoding of a tags extension value.
func NormalizeTags(text string) (string, error) {
	tokens, err := DecodeTags(text)
	if err != nil {
		return "", err
	}
	return CanonicalTags(tokens)
}

// IsCanonicalTags reports whether text is a valid tags value in canonical
// encoding, as every persisted tagged event carries it.
func IsCanonicalTags(text string) bool {
	normalized, err := NormalizeTags(text)
	return err == nil && normalized == text
}

// TagTokens returns the tokens of a persisted event, or nil for an untagged
// event or an invalid value.
func (e *Event) TagTokens() []string {
	if e == nil || e.Tags == "" {
		return nil
	}
	tokens, err := DecodeTags(e.Tags)
	if err != nil {
		return nil
	}
	return tokens
}

// HasAnyTag reports whether the event carries at least one of tokens. Tokens
// match whole and case-sensitively.
func (e *Event) HasAnyTag(tokens []string) bool {
	for _, own := range e.TagTokens() {
		for _, token := range tokens {
			if own == token {
				return true
			}
		}
	}
	return false
}

// PredecessorBoundHashVersion returns the hash version of a new event in the
// current storage format: TaggedHashVersion for tagged events,
// CurrentHashVersion for all others.
func PredecessorBoundHashVersion(event *Event) int {
	if event.Tags != "" {
		return TaggedHashVersion
	}
	return CurrentHashVersion
}

// IsPredecessorBoundHashVersion reports whether a hash version binds the
// predecessor hash. Once a chain contains such a version, every later event
// must use one as well.
func IsPredecessorBoundHashVersion(version int) bool {
	return version == CurrentHashVersion || version == TaggedHashVersion
}
