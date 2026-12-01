-- name: InsertAuditLog :exec
INSERT INTO audit_log (organization_id, actor_id, entity, entity_id, action, diff)
VALUES (@organization_id, sqlc.narg('actor_id'), @entity, @entity_id, @action, @diff);
