package tf

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func Test_Validate_CacheEndpoint_MustBeAnHttpUrl(t *testing.T) {
	for endpoint, valid := range map[string]bool{
		"":                                 true,
		"http://runner-cache:8080":         true,
		"https://cache.example.com/runner": true,
		"runner-cache:8080":                false,
		"ftp://runner-cache":               false,
		"http://":                          false,
	} {
		cfg := Default()
		cfg.CacheEndpoint = endpoint
		assert.Equal(t, valid, cfg.Validate() == nil, endpoint)
	}
}
