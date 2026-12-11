package wire

// UpstreamError carries an upstream HTTP status (plus the provider's business
// code, when known) out of the auth/executor layers so the host can classify
// the failure. The host only surfaces envelope.Error.HTTPStatus (plus the
// optional routing hints), so this type is what makes a 4xx/5xx reach the
// quota/rotation layers instead of being swallowed as a plain plugin error.
type UpstreamError struct {
	Code              string // provider business code, "" for HTTP-level failures
	Message           string
	Status            int // upstream HTTP status, 0 if unknown
	Retryable         bool
	RetryAfterSeconds int
	CredentialScoped  bool
}

func (e *UpstreamError) Error() string {
	return e.Message
}

func NewUpstreamError(status int, code, message string) *UpstreamError {
	return &UpstreamError{Status: status, Code: code, Message: message}
}

func (e *UpstreamError) WithRetryable(retryable bool) *UpstreamError {
	e.Retryable = retryable
	return e
}

// WithRetryAfter records upstream retry guidance, in seconds.
func (e *UpstreamError) WithRetryAfter(seconds int) *UpstreamError {
	if seconds > 0 {
		e.RetryAfterSeconds = seconds
	}
	return e
}

// WithCredentialScoped marks the failure as applying to the whole credential
// rather than only the requested model.
func (e *UpstreamError) WithCredentialScoped(scoped bool) *UpstreamError {
	e.CredentialScoped = scoped
	return e
}
