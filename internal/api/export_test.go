package api

// RollUp exposes rollUp to the black-box tests, which check that the SQL of
// GetTaskStats applies the same rule.
var RollUp = rollUp

// NewTestFailureClassifier builds a FailureClassifier on the handlers
// Register would build from d.
func NewTestFailureClassifier(d Deps, cfg FailureClassifierConfig) (*FailureClassifier, error) {
	h, err := newHandlers(d)
	if err != nil {
		return nil, err
	}
	return NewFailureClassifier(d.Pool, h, d.Logger, cfg), nil
}
