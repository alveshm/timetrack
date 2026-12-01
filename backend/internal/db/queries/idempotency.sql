-- name: LockIdempotencyKey :exec
-- Serializa requisições com a mesma chave da mesma pessoa até o fim da transação.
SELECT pg_advisory_xact_lock(hashtextextended('idempotency:' || @lock_key::text, 0));

-- name: GetIdempotencyKey :one
-- Só vale a chave das últimas 24 h; uma mais antiga é tratada como nova.
SELECT * FROM idempotency_keys
WHERE user_id = @user_id AND key = @key AND created_at > now() - interval '24 hours';

-- name: SaveIdempotencyKey :exec
INSERT INTO idempotency_keys (user_id, key, operation, request_hash, status_code, response)
VALUES (@user_id, @key, @operation, @request_hash, @status_code, @response)
ON CONFLICT (user_id, key) DO UPDATE SET
    operation    = EXCLUDED.operation,
    request_hash = EXCLUDED.request_hash,
    status_code  = EXCLUDED.status_code,
    response     = EXCLUDED.response,
    created_at   = now();

-- name: DeleteExpiredIdempotencyKeys :execrows
DELETE FROM idempotency_keys WHERE created_at < now() - interval '24 hours';
