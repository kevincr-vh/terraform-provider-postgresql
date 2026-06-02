package postgresql

import (
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
)

// plannedSQL is a videahealth fork addition (not upstream).
//
// It surfaces, at plan time, the exact GRANT/REVOKE SQL a grant-ish resource
// will execute on apply. The statements are rendered by the provider's own
// query builders inside a CustomizeDiff, so what shows up in a `terraform plan`
// (and therefore in the Atlantis plan comment) is byte-for-byte what the
// Create/Update path runs — and it is captured in the planfile, preserving the
// plan==apply guarantee.

const plannedSQLKey = "planned_sql"

// plannedSQLSchema returns the read-only attribute definition shared by every
// resource that renders its SQL at plan time.
func plannedSQLSchema() *schema.Schema {
	return &schema.Schema{
		Type:        schema.TypeList,
		Computed:    true,
		Elem:        &schema.Schema{Type: schema.TypeString},
		Description: "The exact SQL statements this resource will execute on apply, rendered at plan time.",
	}
}

// allNewValuesKnown reports whether every listed attribute has a known (i.e.
// non-computed) new value in the diff. If any input is still unknown we cannot
// render the SQL yet and must mark planned_sql as computed instead.
func allNewValuesKnown(d *schema.ResourceDiff, keys ...string) bool {
	for _, k := range keys {
		if !d.NewValueKnown(k) {
			return false
		}
	}
	return true
}

// previousValueGetter returns a getter that yields the prior value for any
// changed attribute and the new value otherwise. This mirrors the revoke step
// of an in-place update, which revokes the previously-granted privileges before
// granting the new set.
func previousValueGetter(d *schema.ResourceDiff) ResourceSchemeGetter {
	return func(name string) any {
		if d.HasChange(name) {
			old, _ := d.GetChange(name)
			return old
		}
		return d.Get(name)
	}
}
