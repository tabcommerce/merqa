# Shared Go infrastructure

Use a named package for a capability shared across services. Keep single-service
code in its `internal` tree and shared business rules in [domain](../domain/).

| Packages | Responsibilities |
|---|---|
| `config`, `observability`, `enginemetrics` | Environment and dotenv loading with environment precedence, JSON logging and internal metrics |
| `http`, `clientip` | REST envelopes, Huma errors, logs and rate keys. Walk forwarded addresses from the right past trusted proxies and group IPv6 by /64. |
| `publichttp` | Validate and pin public destinations at dial time, disable proxy inheritance and redirects, bound concurrent requests per host |
| `db`, `pgroles`, `schemaversion`, `pgtest` | PostgreSQL pools, role grants, migration checks and isolated local tests |
| `storeidentity`, `fence`, `wake` | Instance identity, lease ownership and durable task scheduling |
| `sealedbox`, `reviewtoken` | Public-key sealing and opaque expiring review credentials |
| `renderworker`, `membudget` | Bound renderer processes, execution time, memory and input/output size |
| `assetstore`, `fsync`, `bytecache` | Content-addressed assets, durable writes and byte-bounded LRU caching |
| `riverqueue`, `eventbus` | River queue and migrations, SQL event log, consumers and retention |
| `csvdata`, `fxrates` | Bounded CSV parsing and formula escaping, daily rates and exact cross conversion |
| `email`, `payments`, `shippinglabels`, `klaviyo` | Provider transports and adapters |
| `externalapp`, `storefrontaccess`, `challenge` | External authorization, storefront access and verification |
