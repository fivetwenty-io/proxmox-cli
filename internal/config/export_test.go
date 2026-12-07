package config

// NewUndecodedLabForTest returns a placeholder Lab for an inline entry that
// failed to decode and kept no raw value.
func NewUndecodedLabForTest(err error) *Lab {
	return &Lab{decodeErr: err}
}
