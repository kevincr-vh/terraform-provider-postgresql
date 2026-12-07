package postgresql

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/lib/pq"
)

// postgresql_role_parameter is a videahealth fork addition (not upstream).
//
// It owns one entry of a role's default configuration (ALTER ROLE ... SET),
// for any parameter and for a role this provider may not manage at all.
// postgresql_role only knows search_path, statement_timeout,
// idle_in_transaction_session_timeout and role; this is how a role gets a
// setting such as pgaudit.log.

const (
	roleParamRoleAttr      = "role"
	roleParamParameterAttr = "parameter"
	roleParamValueAttr     = "value"

	// One row per matching entry of pg_roles.rolconfig ("name=value"). Postgres
	// stores a known parameter under its canonical name, so compare without case.
	getRoleParameterQuery = `
SELECT
  substr(cfg, strpos(cfg, '=') + 1)
FROM
  pg_roles r,
  unnest(r.rolconfig) AS cfg
WHERE
  r.rolname = $1 AND
  lower(split_part(cfg, '=', 1)) = lower($2);
`
)

// A parameter name cannot be sent as a bind value or quoted as one identifier
// (pgaudit.log is two), so only plain dotted names are accepted.
var roleParameterNameRegexp = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_$]*)*$`)

// Settings postgresql_role already owns. Declaring one here as well would have
// the two resources overwrite each other.
var roleParametersOwnedByRole = map[string]string{
	"search_path":                         roleSearchPathAttr,
	"statement_timeout":                   roleStatementTimeoutAttr,
	"idle_in_transaction_session_timeout": roleIdleInTransactionSessionTimeoutAttr,
	"role":                                roleAssumeRoleAttr,
}

func resourcePostgreSQLRoleParameter() *schema.Resource {
	return &schema.Resource{
		Create: PGResourceFunc(resourcePostgreSQLRoleParameterSet),
		Update: PGResourceFunc(resourcePostgreSQLRoleParameterSet),
		Read:   PGResourceFunc(resourcePostgreSQLRoleParameterRead),
		Delete: PGResourceFunc(resourcePostgreSQLRoleParameterDelete),

		CustomizeDiff: resourcePostgreSQLRoleParameterPlannedSQL,

		Schema: map[string]*schema.Schema{
			roleParamRoleAttr: {
				Type:        schema.TypeString,
				Required:    true,
				ForceNew:    true,
				Description: "The name of the role whose default configuration is set",
			},
			roleParamParameterAttr: {
				Type:         schema.TypeString,
				Required:     true,
				ForceNew:     true,
				ValidateFunc: validateRoleParameterName,
				Description:  "The configuration parameter to set for the role, e.g. pgaudit.log",
			},
			roleParamValueAttr: {
				Type:        schema.TypeString,
				Required:    true,
				Description: "The value the role's sessions start with, sent as one string literal",
			},
			"planned_sql": plannedSQLSchema(),
		},
	}
}

func validateRoleParameterName(v any, k string) ([]string, []error) {
	name, _ := v.(string)
	if !roleParameterNameRegexp.MatchString(name) {
		return nil, []error{fmt.Errorf("%q is not a valid configuration parameter name: %q", k, name)}
	}
	if attr, ok := roleParametersOwnedByRole[strings.ToLower(name)]; ok {
		return nil, []error{fmt.Errorf(
			"%q: %s is managed by the %s attribute of postgresql_role, not by postgresql_role_parameter",
			k, name, attr,
		)}
	}
	return nil, nil
}

// resourcePostgreSQLRoleParameterPlannedSQL stamps the ALTER ROLE statement the
// apply will run onto planned_sql, like the grant resources do.
func resourcePostgreSQLRoleParameterPlannedSQL(_ context.Context, d *schema.ResourceDiff, _ interface{}) error {
	keys := []string{roleParamRoleAttr, roleParamParameterAttr, roleParamValueAttr}

	if d.Id() != "" {
		changed := false
		for _, k := range keys {
			if d.HasChange(k) {
				changed = true
				break
			}
		}
		if !changed {
			return nil
		}
	}

	if !allNewValuesKnown(d, keys...) {
		return d.SetNewComputed(plannedSQLKey)
	}

	return d.SetNew(plannedSQLKey, []string{createSetRoleParameterQuery(d.Get)})
}

func resourcePostgreSQLRoleParameterSet(db *DBConnection, d *schema.ResourceData) error {
	query := createSetRoleParameterQuery(d.Get)
	if _, err := db.Exec(query); err != nil {
		return fmt.Errorf(
			"could not set %s for role %s: %w",
			d.Get(roleParamParameterAttr), d.Get(roleParamRoleAttr), err,
		)
	}

	d.SetId(generateRoleParameterID(d))

	// Persist the rendered SQL so the Computed planned_sql survives apply.
	if err := d.Set(plannedSQLKey, []string{query}); err != nil {
		return err
	}

	return readRoleParameter(db, d)
}

func resourcePostgreSQLRoleParameterRead(db *DBConnection, d *schema.ResourceData) error {
	return readRoleParameter(db, d)
}

func resourcePostgreSQLRoleParameterDelete(db *DBConnection, d *schema.ResourceData) error {
	role := d.Get(roleParamRoleAttr).(string)

	// A dropped role took its settings with it; RESET on it would only fail.
	var exists bool
	if err := db.QueryRow("SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)", role).Scan(&exists); err != nil {
		return fmt.Errorf("could not check that role %s exists: %w", role, err)
	}
	if !exists {
		return nil
	}

	if _, err := db.Exec(createResetRoleParameterQuery(d.Get)); err != nil {
		return fmt.Errorf("could not reset %s for role %s: %w", d.Get(roleParamParameterAttr), role, err)
	}

	return nil
}

func readRoleParameter(db QueryAble, d *schema.ResourceData) error {
	var value string

	err := db.QueryRow(
		getRoleParameterQuery, d.Get(roleParamRoleAttr), d.Get(roleParamParameterAttr),
	).Scan(&value)
	switch {
	case err == sql.ErrNoRows:
		log.Printf("[WARN] PostgreSQL role parameter (%q) not found", d.Id())
		d.SetId("")
		return nil
	case err != nil:
		return fmt.Errorf("error reading role parameter: %w", err)
	}

	d.Set(roleParamValueAttr, value)
	d.SetId(generateRoleParameterID(d))

	return nil
}

func createSetRoleParameterQuery(getter ResourceSchemeGetter) string {
	role, _ := getter(roleParamRoleAttr).(string)
	parameter, _ := getter(roleParamParameterAttr).(string)
	value, _ := getter(roleParamValueAttr).(string)

	return fmt.Sprintf(
		"ALTER ROLE %s SET %s TO %s",
		pq.QuoteIdentifier(role), parameter, pq.QuoteLiteral(value),
	)
}

func createResetRoleParameterQuery(getter ResourceSchemeGetter) string {
	role, _ := getter(roleParamRoleAttr).(string)
	parameter, _ := getter(roleParamParameterAttr).(string)

	return fmt.Sprintf("ALTER ROLE %s RESET %s", pq.QuoteIdentifier(role), parameter)
}

func generateRoleParameterID(d *schema.ResourceData) string {
	return strings.Join([]string{d.Get(roleParamRoleAttr).(string), d.Get(roleParamParameterAttr).(string)}, "/")
}
