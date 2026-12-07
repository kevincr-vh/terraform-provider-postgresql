package postgresql

import (
	"database/sql"
	"fmt"
	"regexp"
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/resource"
	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/hashicorp/terraform-plugin-sdk/v2/terraform"
)

func TestRoleParameterQueries(t *testing.T) {
	cases := []struct {
		resource      map[string]any
		expectedSet   string
		expectedReset string
	}{
		{
			resource: map[string]any{
				"role":      "jane",
				"parameter": "pgaudit.log",
				"value":     "write,ddl,role",
			},
			expectedSet:   `ALTER ROLE "jane" SET pgaudit.log TO 'write,ddl,role'`,
			expectedReset: `ALTER ROLE "jane" RESET pgaudit.log`,
		},
		{
			// A role name is quoted as an identifier, a value as a literal.
			resource: map[string]any{
				"role":      `john.o"doe`,
				"parameter": "application_name",
				"value":     "it's",
			},
			expectedSet:   `ALTER ROLE "john.o""doe" SET application_name TO 'it''s'`,
			expectedReset: `ALTER ROLE "john.o""doe" RESET application_name`,
		},
	}

	for _, c := range cases {
		getter := schema.TestResourceDataRaw(t, resourcePostgreSQLRoleParameter().Schema, c.resource).Get
		if out := createSetRoleParameterQuery(getter); out != c.expectedSet {
			t.Fatalf("error matching output and expected: %#v vs %#v", out, c.expectedSet)
		}
		if out := createResetRoleParameterQuery(getter); out != c.expectedReset {
			t.Fatalf("error matching output and expected: %#v vs %#v", out, c.expectedReset)
		}
	}
}

func TestValidateRoleParameterName(t *testing.T) {
	cases := []struct {
		name  string
		valid bool
	}{
		{"pgaudit.log", true},
		{"log_statement", true},
		{"work_mem", true},
		{"", false},
		{"pgaudit.log; DROP ROLE jane", false},
		{"pgaudit.log TO 'none' --", false},
		{`"pgaudit.log"`, false},
		{".log", false},
		// Owned by postgresql_role attributes.
		{"statement_timeout", false},
		{"Statement_Timeout", false},
		{"idle_in_transaction_session_timeout", false},
		{"search_path", false},
		{"role", false},
	}

	for _, c := range cases {
		_, errs := validateRoleParameterName(c.name, "parameter")
		if valid := len(errs) == 0; valid != c.valid {
			t.Fatalf("parameter %q: expected valid=%t, got errors %v", c.name, c.valid, errs)
		}
	}
}

func TestAccPostgresqlRoleParameter(t *testing.T) {
	skipIfNotAcc(t)

	config := getTestConfig(t)
	dsn := config.connStr("postgres")

	// The role exists outside Terraform: the resource must not need to manage it.
	// work_mem is settable without superuser, so this also runs in the RDS-like suite.
	dbSuffix, teardown := setupTestDatabase(t, false, true)
	defer teardown()

	_, roleName := getTestDBNames(dbSuffix)

	roleParameterConfig := func(value string) string {
		return fmt.Sprintf(`
	resource postgresql_role_parameter "work_mem" {
		role      = "%s"
		parameter = "work_mem"
		value     = "%s"
	}
	`, roleName, value)
	}

	resource.Test(t, resource.TestCase{
		PreCheck:     func() { testAccPreCheck(t) },
		Providers:    testAccProviders,
		CheckDestroy: checkRoleParameter(t, dsn, roleName, "work_mem", nil),
		Steps: []resource.TestStep{
			{
				Config: roleParameterConfig("64MB"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("postgresql_role_parameter.work_mem", "id", roleName+"/work_mem"),
					resource.TestCheckResourceAttr("postgresql_role_parameter.work_mem", "value", "64MB"),
					resource.TestCheckResourceAttr(
						"postgresql_role_parameter.work_mem", "planned_sql.0",
						fmt.Sprintf(`ALTER ROLE "%s" SET work_mem TO '64MB'`, roleName),
					),
					checkRoleParameter(t, dsn, roleName, "work_mem", strPtr("64MB")),
				),
			},
			{
				// A value change is an in-place update.
				Config: roleParameterConfig("32MB"),
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("postgresql_role_parameter.work_mem", "value", "32MB"),
					resource.TestCheckResourceAttr(
						"postgresql_role_parameter.work_mem", "planned_sql.0",
						fmt.Sprintf(`ALTER ROLE "%s" SET work_mem TO '32MB'`, roleName),
					),
					checkRoleParameter(t, dsn, roleName, "work_mem", strPtr("32MB")),
				),
			},
			{
				// A value changed by hand is drift, and the next apply puts it back.
				PreConfig: func() {
					dbExecute(t, dsn, fmt.Sprintf("ALTER ROLE %s SET work_mem TO '8MB'", roleName))
				},
				Config: roleParameterConfig("32MB"),
				Check:  checkRoleParameter(t, dsn, roleName, "work_mem", strPtr("32MB")),
			},
			{
				// So is a setting removed by hand.
				PreConfig: func() {
					dbExecute(t, dsn, fmt.Sprintf("ALTER ROLE %s RESET work_mem", roleName))
				},
				Config: roleParameterConfig("32MB"),
				Check:  checkRoleParameter(t, dsn, roleName, "work_mem", strPtr("32MB")),
			},
		},
	})
}

// A custom-prefixed parameter (pgaudit.log) next to the settings postgresql_role
// owns on the same role: neither resource may disturb the other.
func TestAccPostgresqlRoleParameter_WithManagedRole(t *testing.T) {
	skipIfNotAcc(t)
	skipIfNotSuperuser(t)

	config := getTestConfig(t)
	dsn := config.connStr("postgres")

	roleConfig := `
	resource postgresql_role "audited" {
		name              = "tf_tests_role_parameter"
		login             = true
		statement_timeout = 30000
	}
	resource postgresql_role_parameter "pgaudit_log" {
		role      = postgresql_role.audited.name
		parameter = "pgaudit.log"
		value     = "write,ddl,role"
	}
	`

	resource.Test(t, resource.TestCase{
		PreCheck:  func() { testAccPreCheck(t) },
		Providers: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: roleConfig,
				Check: resource.ComposeTestCheckFunc(
					resource.TestCheckResourceAttr("postgresql_role.audited", "statement_timeout", "30000"),
					resource.TestCheckResourceAttr("postgresql_role_parameter.pgaudit_log", "value", "write,ddl,role"),
					checkRoleParameter(t, dsn, "tf_tests_role_parameter", "pgaudit.log", strPtr("write,ddl,role")),
					checkRoleParameter(t, dsn, "tf_tests_role_parameter", "statement_timeout", strPtr("30000")),
				),
			},
			{
				// Same config again: no diff on either resource.
				Config:   roleConfig,
				PlanOnly: true,
			},
		},
	})
}

func TestAccPostgresqlRoleParameter_OwnedByRole(t *testing.T) {
	skipIfNotAcc(t)

	resource.Test(t, resource.TestCase{
		PreCheck:  func() { testAccPreCheck(t) },
		Providers: testAccProviders,
		Steps: []resource.TestStep{
			{
				Config: `
	resource postgresql_role_parameter "timeout" {
		role      = "anyone"
		parameter = "statement_timeout"
		value     = "30000"
	}
	`,
				ExpectError: regexp.MustCompile("managed by the statement_timeout attribute of postgresql_role"),
			},
		},
	})
}

func strPtr(s string) *string { return &s }

// checkRoleParameter checks the role's stored setting: expected nil means the
// parameter must not be set for the role.
func checkRoleParameter(t *testing.T, dsn, role, parameter string, expected *string) resource.TestCheckFunc {
	return func(s *terraform.State) error {
		db, err := sql.Open("postgres", dsn)
		if err != nil {
			t.Fatalf("could to create connection pool: %v", err)
		}
		defer closeDB(t, db)

		var value string
		err = db.QueryRow(getRoleParameterQuery, role, parameter).Scan(&value)

		switch {
		case err == sql.ErrNoRows:
			if expected != nil {
				return fmt.Errorf("Role %s has no %s setting, expected %q", role, parameter, *expected)
			}
			return nil
		case err != nil:
			t.Fatalf("could not check role parameter: %v", err)
		}

		if expected == nil {
			return fmt.Errorf("Role %s still has %s=%s", role, parameter, value)
		}
		if value != *expected {
			return fmt.Errorf("Role %s has %s=%s, expected %q", role, parameter, value, *expected)
		}
		return nil
	}
}
