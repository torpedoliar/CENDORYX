# Cendoryx — Domain Context

This is the shared vocabulary for the first backend slice. Terms describe product meaning, not database tables or transport.

| Term | Meaning |
|---|---|
| Platform | One Cendoryx installation, Cloud or on-premises. |
| Partner | A reseller or managed-service provider serving multiple customers. |
| Tenant | One customer company; its data and administrative actions are isolated from other customers. |
| Site | A physical location belonging to one Tenant. |
| Group | A set of Devices at one Site that share an assigned Policy and operating mode. |
| Device | A corporate-owned Android or Windows endpoint registered to a Tenant. |
| Enrollment Token | Time-limited, optionally usage-limited invitation to add a Device to one Group. |
| Policy | Named rule set assigned to a Group. A published version is immutable. |
| Command | A one-off requested action against a Device. Queued means accepted for later delivery, not executed. |
| Operator | A worker identified by Employee ID, unique within a Tenant, who can use Shared–Login Devices. |
| Shift Session | A period when one Operator holds one Device. The session can end explicitly or be closed when the Operator logs in elsewhere. |
| Custody | Historical answer to who held a Device at a given time. Anonymous mode records only site/group and shift, never a named holder. |
| App Release | A specific signed version of one managed app, in Pilot or Stable channel. A release record does not itself imply installation. |
| Seat | The right to register one Device under a Tenant's license. |
| Admin | A dashboard user acting within a Tenant/Partner role; not the same as an Operator. |
| Alert | A condition derived from Device state or events that needs triage; acknowledgement is not remediation. |

See [full glossary](docs/glossary.md) for additional terms and [decisions](docs/decisions/README.md) for rationale.
