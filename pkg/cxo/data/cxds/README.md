CXDS
====

CXDS is the CX data store. It implements the `CXDS` interface of
[pkg/cxo/data](../cxds.go). There is one on disk, based on
[bbolt](https://github.com/0magnet/bbolt), and one in memory.


## Schema

Schema is simple

```
hash - > {rc, object}
```

Where the `hash` is SHA256 hash of the object. The object is any non-blank
`[]byte`. And the `rc` is references counter. The `rc` is number of other
objects that point to this one.

---
