package documentstore

type StoredDocumentWriteGenerations interface {
	StoredDocumentWriteGeneration() uint64
}

func (d documentVault) StoredDocumentWriteGeneration() uint64 {
	d.writeBoundary.mutex.Lock()
	defer d.writeBoundary.mutex.Unlock()

	return d.writeBoundary.completedWrites
}
