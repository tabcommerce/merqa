-- name: PruneHostSSOTickets :execrows
-- One bounded batch of ticket ids past their expiry (host_sso_tickets_expires_idx); a ticket
-- that old is refused for its age, so its id no longer needs remembering.
DELETE FROM host_sso_tickets WHERE jti IN (
 SELECT jti FROM host_sso_tickets WHERE expires_at < sqlc.arg(cutoff)::timestamptz ORDER BY expires_at LIMIT sqlc.arg(max_rows)::int
);
