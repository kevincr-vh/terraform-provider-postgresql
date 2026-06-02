package postgresql

import (
	"testing"

	"github.com/hashicorp/terraform-plugin-sdk/v2/helper/schema"
	"github.com/stretchr/testify/assert"
)

// getterFromMap adapts a plain map to the ResourceSchemeGetter signature the
// query builders expect, so we can exercise them without a *schema.ResourceData
// or a live database.
func getterFromMap(m map[string]any) ResourceSchemeGetter {
	return func(key string) any { return m[key] }
}

func strSet(values ...any) *schema.Set {
	return schema.NewSet(schema.HashString, values)
}

// These tests pin the SQL rendered for planned_sql to the SQL the apply path
// executes: both planned_sql (CustomizeDiff) and the Create/Update path call the
// same builder functions, so asserting the builders' output guards the
// "shown == executed" invariant for the fork's planned_sql feature.

func TestCreateGrantQueryRendersExpectedSQL(t *testing.T) {
	cases := []struct {
		name       string
		fields     map[string]any
		privileges []string
		want       string
	}{
		{
			name: "all tables in schema",
			fields: map[string]any{
				"object_type":       "table",
				"schema":            "public",
				"role":              "jane",
				"objects":           strSet(),
				"columns":           strSet(),
				"with_grant_option": false,
			},
			privileges: []string{"SELECT"},
			want:       `GRANT SELECT ON ALL TABLES IN SCHEMA "public" TO "jane"`,
		},
		{
			name: "database with grant option",
			fields: map[string]any{
				"object_type":       "database",
				"database":          "appdb",
				"role":              "jane",
				"objects":           strSet(),
				"columns":           strSet(),
				"with_grant_option": true,
			},
			privileges: []string{"CONNECT"},
			want:       `GRANT CONNECT ON DATABASE "appdb" TO "jane" WITH GRANT OPTION`,
		},
		{
			name: "specific tables",
			fields: map[string]any{
				"object_type":       "table",
				"schema":            "public",
				"role":              "jane",
				"objects":           strSet("accounts"),
				"columns":           strSet(),
				"with_grant_option": false,
			},
			privileges: []string{"SELECT"},
			want:       `GRANT SELECT ON TABLE "public"."accounts" TO "jane"`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := createGrantQuery(getterFromMap(tc.fields), tc.privileges)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestCreateRevokeQueryRendersExpectedSQL(t *testing.T) {
	fields := map[string]any{
		"object_type": "table",
		"schema":      "public",
		"role":        "jane",
		"objects":     strSet(),
		"privileges":  strSet("SELECT"),
		"columns":     strSet(),
	}

	got := createRevokeQuery(getterFromMap(fields))
	assert.Equal(t, `REVOKE ALL PRIVILEGES ON ALL TABLES IN SCHEMA "public" FROM "jane"`, got)
}

func TestCreateGrantRoleQueryRendersExpectedSQL(t *testing.T) {
	fields := map[string]any{
		"role":              "app_user",
		"grant_role":        "readonly",
		"with_admin_option": false,
	}
	getter := getterFromMap(fields)

	assert.Equal(t, `GRANT "readonly" TO "app_user"`, createGrantRoleQuery(getter))
	assert.Equal(t, `REVOKE "readonly" FROM "app_user"`, createRevokeRoleQuery(getter))

	fields["with_admin_option"] = true
	assert.Equal(t, `GRANT "readonly" TO "app_user" WITH ADMIN OPTION`, createGrantRoleQuery(getterFromMap(fields)))
}

func TestCreateDefaultPrivilegesQueriesRenderExpectedSQL(t *testing.T) {
	fields := map[string]any{
		"role":              "readonly",
		"owner":             "app_owner",
		"schema":            "public",
		"object_type":       "table",
		"with_grant_option": false,
	}
	getter := getterFromMap(fields)

	assert.Equal(t,
		`ALTER DEFAULT PRIVILEGES FOR ROLE "app_owner" IN SCHEMA "public" REVOKE ALL ON TABLES FROM "readonly"`,
		createDefaultPrivilegesRevokeQuery(getter),
	)
	assert.Equal(t,
		`ALTER DEFAULT PRIVILEGES FOR ROLE "app_owner" IN SCHEMA "public" GRANT SELECT ON TABLES TO "readonly"`,
		createDefaultPrivilegesGrantQuery(getter, []string{"SELECT"}),
	)
}
