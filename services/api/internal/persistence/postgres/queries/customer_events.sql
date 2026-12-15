-- name: GetGoogleTagContainer :one
SELECT COALESCE((SELECT container_id FROM google_tag_containers),'')::text;

-- name: SaveGoogleTagContainer :exec
WITH changed AS (
INSERT INTO google_tag_containers(container_id) VALUES($1)
ON CONFLICT(singleton) DO UPDATE SET container_id=EXCLUDED.container_id WHERE google_tag_containers.container_id<>EXCLUDED.container_id RETURNING 1
)
INSERT INTO edge_cache_state(generation) SELECT 1 FROM changed
ON CONFLICT(singleton) DO UPDATE SET generation=edge_cache_state.generation+1;
