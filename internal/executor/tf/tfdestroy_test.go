package tf

import (
	"testing"

	"github.com/hashicorp/go-version"
	"github.com/hashicorp/terraform-exec/tfexec"
	"github.com/stretchr/testify/assert"
)

func Test_DestroyOptions_SuppressForgetErrorsOnlyForSupportingTofu(t *testing.T) {
	withoutSuppress := []tfexec.DestroyOption{stateLockTimeout()}
	withSuppress := []tfexec.DestroyOption{stateLockTimeout(), tfexec.Dir("-suppress-forget-errors")}
	ver := func(v string) *version.Version { return version.Must(version.NewVersion(v)) }

	assert.Equal(t, withSuppress, destroyOptions(ver("1.12.0")))
	assert.Equal(t, withSuppress, destroyOptions(ver("1.13.2")))
	assert.Equal(t, withoutSuppress, destroyOptions(ver("1.11.5")), "OpenTofu before 1.12 rejects the flag")
	assert.Equal(t, withoutSuppress, destroyOptions(ver("1.4.4")), "Terraform has no such flag")
}
