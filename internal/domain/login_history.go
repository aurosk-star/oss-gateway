package domain

import "time"

type LoginEvent struct {
	Method    string    `json:"method"`
	CreatedAt time.Time `json:"created_at"`
}
