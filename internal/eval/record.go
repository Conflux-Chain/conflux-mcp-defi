package eval

import (
	"encoding/json"
	"math"
	"time"
)

// Nil means unreported. A zero supplied by the model is a known cost.
type Usage struct {
	Input  *int64 `json:"prompt_tokens"`
	Output *int64 `json:"completion_tokens"`
}

func knownTokens(u Usage) (int64, bool) {
	if u.Input == nil || u.Output == nil || *u.Input < 0 || *u.Output < 0 || *u.Input > math.MaxInt64-*u.Output {
		return 0, false
	}
	return *u.Input + *u.Output, true
}

// A retry gets its own row. Wait belongs to the request that caused it.
type Attempt struct {
	Usage
	Model      string        `json:"model,omitempty"`
	HTTPStatus int           `json:"httpStatus"`
	Retry      bool          `json:"retry"`
	Elapsed    time.Duration `json:"elapsedNs"`
	Wait       time.Duration `json:"waitNs"`
}

type FinishAttempt struct {
	ID      string        `json:"id"`
	Failed  bool          `json:"failed"`
	Elapsed time.Duration `json:"elapsedNs"`
	// Preserve wallet previews even if the model corrects a malformed answer.
	RejectedWallet json.RawMessage `json:"rejectedWallet,omitempty"`
}

// The pair runner supplies ID, Round and Group outside the model conversation.
type Record struct {
	ID        int             `json:"id"`
	Round     int             `json:"round"`
	Group     string          `json:"group"`
	ChainID   int             `json:"chainId"`
	Status    string          `json:"status"`
	Elapsed   time.Duration   `json:"elapsedNs"`
	Discovery time.Duration   `json:"discoveryNs"`
	Attempts  []Attempt       `json:"attempts"`
	Events    []Evidence      `json:"events"`
	Finishes  []FinishAttempt `json:"finishes"`
	Answer    json.RawMessage `json:"answer,omitempty"`
}
