---
layout: "postgresql"
page_title: "PostgreSQL: postgresql_role_parameter"
sidebar_current: "docs-postgresql-resource-postgresql_role_parameter"
description: |-
  Sets one configuration parameter in a role's default configuration.
---

# postgresql\_role\_parameter

The ``postgresql_role_parameter`` resource sets one configuration parameter for a role
(``ALTER ROLE ... SET``), so every new session of that role starts with it. The role does not
have to be managed by this provider.

``postgresql_role`` already owns ``search_path``, ``statement_timeout``,
``idle_in_transaction_session_timeout`` and ``role`` (``assume_role``); those four are refused
here. Use this resource for any other parameter.

~> **Note:** This resource is a videahealth fork addition; it is not in the upstream provider.

## Usage

```hcl
resource "postgresql_role_parameter" "jane_pgaudit" {
  role      = "jane"
  parameter = "pgaudit.log"
  value     = "write,ddl,role"
}
```

The setting is read at login. A session that is already open keeps what it started with.

Destroying the resource runs ``ALTER ROLE ... RESET``, unless the role is already gone.

There is no importer. Declaring a parameter the role already has adopts it: the first apply
sets it again.

## Argument Reference

* `role` - (Required) The name of the role. Changing it forces a new resource.
* `parameter` - (Required) The configuration parameter, e.g. `pgaudit.log`. A plain or dotted
  name only. Changing it forces a new resource.
* `value` - (Required) The value, sent as one string literal. A list-valued parameter whose
  elements Postgres quotes separately (`session_preload_libraries` and the like) is stored as
  a single element.

## Attribute Reference

* `planned_sql` - The `ALTER ROLE` statement the apply runs, rendered at plan time.

## Privileges

Setting a parameter for another role needs `CREATEROLE` (or superuser). A parameter only a
superuser may set, such as `pgaudit.log`, also needs superuser or, from PostgreSQL 15,
`SET` privilege on that parameter (`GRANT SET ON PARAMETER`). The role itself cannot change
such a parameter in its own session.
