package vault

type KeyspaceProjection[V any] struct {
	keyspace Keyspace[V]
}

func ProjectKeyspace[Source, Projection any](
	keyspace *Keyspace[Source],
	codec Codec[Projection],
) *KeyspaceProjection[Projection] {
	return &KeyspaceProjection[Projection]{
		keyspace: Keyspace[Projection]{name: keyspace.name, codec: codec},
	}
}

func (projection *KeyspaceProjection[V]) Get(tx *Txn, key Key) (V, bool, error) {
	return projection.keyspace.Get(tx, key)
}
