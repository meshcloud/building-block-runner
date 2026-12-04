package tf

import (
	"errors"
	"fmt"
	"net/url"

	"github.com/meshcloud/building-block-runner/v2/internal/config/xtime"
)

type Config struct {
	CacheDir              string                       `json:"cacheDir"         env:"CACHE_DIR"`
	CacheEndpoint         string                       `json:"cacheEndpoint"    env:"CACHE_ENDPOINT"`
	SkipHostKeyValidation bool                         `json:"insecureHostKeys" env:"INSECURE_HOST_KEYS"`
	InitTimeout           xtime.Duration[xtime.Minute] `json:"initTimeout"      env:"INIT_TIMEOUT"`
	InitRetries           int                          `json:"initRetries"      env:"INIT_RETRIES"`
	AbortGrace            xtime.Duration[xtime.Second] `json:"abortGrace" env:"ABORT_GRACE"`
}

func Default() Config {
	return Config{
		InitTimeout: xtime.Minutes(5),
		InitRetries: 3,
		AbortGrace:  xtime.Seconds(60),
	}
}

func (cfg Config) Validate() error {
	var errs []error
	if cfg.InitTimeout.Duration <= 0 {
		errs = append(errs, errors.New("tf.initTimeout must be positive"))
	}
	if cfg.InitRetries < 0 {
		errs = append(errs, errors.New("tf.initRetries must not be negative"))
	}
	if cfg.AbortGrace.Duration <= 0 {
		errs = append(errs, errors.New("tf.abortGrace must be positive"))
	}
	if cfg.CacheEndpoint != "" {
		if endpoint, err := url.Parse(cfg.CacheEndpoint); err != nil || (endpoint.Scheme != "http" && endpoint.Scheme != "https") || endpoint.Host == "" {
			errs = append(errs, fmt.Errorf("tf.cacheEndpoint %q is no http or https URL", cfg.CacheEndpoint))
		}
	}
	return errors.Join(errs...)
}
