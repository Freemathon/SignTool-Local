package builders

import (
	"net/http"
)

func MakeClient() *http.Client {
	return http.DefaultClient
}

type Builder interface {
	Trigger() error
	Status() Status
}

// static check to ensure all methods are implemented
// LocalSignTools only uses Integrated builder
var _ = []Builder{&Integrated{}}
