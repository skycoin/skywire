# Route finder

The route finder answers which way packets can go between two visors. It reads
the transports from the store of the transport discovery.

```bash
skywire svc rf --redis redis://localhost:6379
```

It listens on `:9092`.

## Definitions of `hop` term
In general graph theory, a **hop** refers to the traversal from one vertex to another via an edge. But here, we consider hop as visors between source and destination. For example, for A -> B -> C -> D -> E, number of hops from visor A to E is 3.

## API endpoints

### GET `/health`
Gets the health info of the service. e.g.
```
{
    "build_info": {
        "version": "v1.0.1-267-ge1617c5b",
        "commit": "e1617c5b0121182cfd2b610dc518e4753e56440e",
        "date": "2022-10-25T11:01:52Z"
    },
    "started_at": "2022-10-25T11:10:45.152629597Z"
}
```

### POST `/routes`
Gets the available routes for a specific source and destination public key and the available reverse routes from destination to source.
Optionally with custom min and max hop parameters.
Body:
```
{
    "edges": [["<src-pk>", "<dst-pk>"]],
    "opts": {
        "min_hops": 0,
        "max_hops": 0
    }
}
```
