-- The planner prices the membership query in the hundreds of millions whatever
-- the store's size, far above jit_above_cost, so with jit on PostgreSQL compiled
-- it before every run: about 0.9 s of compilation for a few milliseconds of
-- work, on every product save. The function runs without JIT in any session,
-- including one that left jit at the server's default. Its plan_cache_mode
-- setting from migration 000016 stays.
ALTER FUNCTION commerce.recompute_collection_members(bigint[], bigint[], uuid) SET jit TO 'off';
