---
paths:
  - 'spots/**'
  - 'retrieval/**'
  - 'search/**'
  - 'newznab/**'
---

Use one visibility predicate and one category mapping. Normalize identifiers at write time. Group facets by root and letter, fold singleton groups into JSONB containment and bind alternatives with the any-key operator. Order by posting time then ID.

Lock target message IDs even when missing. Check verified signer, time window and retained decisions. Never recreate moderated rows. Conditional enrichment uses both ID and version. Commit counts, changes and contiguous checkpoints on the advisory lock connection before evicting media. Cancel and drain workers on error. Keep network I/O out of transactions. Never put secrets into shared props or logs.
