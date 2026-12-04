package cache

import (
	"fmt"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/api/resource"
)

// ParseMaxSize takes a percentage of the volume of dir, such as 80%, or a byte size, such as 20Gi.
func ParseMaxSize(value, dir string) (int64, error) {
	if percent, ok := strings.CutSuffix(value, "%"); ok {
		share, err := strconv.ParseFloat(percent, 64)
		if err != nil || share <= 0 || share > 100 {
			return 0, fmt.Errorf("-max-size %q is no percentage between 0 and 100", value)
		}
		size, err := volumeSize(dir)
		if err != nil {
			return 0, fmt.Errorf("measure the volume of %s: %w", dir, err)
		}
		return int64(float64(size) * share / 100), nil
	}
	quantity, err := resource.ParseQuantity(value)
	if err != nil || quantity.Sign() <= 0 {
		return 0, fmt.Errorf("-max-size %q is neither a percentage nor a positive byte size", value)
	}
	return quantity.Value(), nil
}
