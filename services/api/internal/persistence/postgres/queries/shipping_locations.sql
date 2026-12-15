-- name: ShippingLocations :many
-- The stock locations an option's rate can ship from, best rank first. Location 0 holds
-- stock that was never assigned to a location: a rate cannot name it, so it is not listed.
SELECT location_id,coalesce(nullif(l.name,''),(SELECT name FROM stores WHERE singleton),'')::text AS name,country_code,active,fulfills_online,pickup_enabled
FROM commerce.stock_locations l WHERE location_id > 0
ORDER BY rank,location_id;
