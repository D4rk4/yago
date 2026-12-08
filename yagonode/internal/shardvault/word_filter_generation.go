package shardvault

import (
	"crypto/rand"
	"fmt"

	bolt "go.etcd.io/bbolt"

	"github.com/D4rk4/yago/yagonode/internal/vault"
)

const (
	wordFilterGenerationBucket = "__word_filter_generation__"
	wordFilterGenerationKey    = "generation"
)

var (
	newWordFilterGeneration    = rand.Read
	updateWordFilterGeneration = (*bolt.DB).Update
	deleteWordFilterGeneration = (*bolt.Tx).DeleteBucket
	createWordFilterGeneration = (*bolt.Tx).CreateBucketIfNotExists
	storeWordFilterGeneration  = (*bolt.Bucket).Put
)

func reservedBucket(name vault.Name) bool {
	return name == vault.Name(rootRecordQuarantineBucket) ||
		name == vault.Name(rootRecordConflictBucket) ||
		name == vault.Name(wordFilterGenerationBucket)
}

func saveWordFilterGeneration(database *bolt.DB) error {
	var generation [16]byte
	if _, err := newWordFilterGeneration(generation[:]); err != nil {
		return fmt.Errorf("create word filter generation: %w", err)
	}
	if err := updateWordFilterGeneration(database, func(tx *bolt.Tx) error {
		bucket, err := createWordFilterGeneration(tx, []byte(wordFilterGenerationBucket))
		if err != nil {
			return fmt.Errorf("create word filter generation bucket: %w", err)
		}
		if err := storeWordFilterGeneration(
			bucket,
			[]byte(wordFilterGenerationKey),
			generation[:],
		); err != nil {
			return fmt.Errorf("store word filter generation: %w", err)
		}
		return nil
	}); err != nil {
		return fmt.Errorf("commit word filter generation: %w", err)
	}
	return nil
}

func consumeWordFilterGeneration(database *bolt.DB) error {
	var present bool
	if err := database.View(func(tx *bolt.Tx) error {
		present = tx.Bucket([]byte(wordFilterGenerationBucket)) != nil
		return nil
	}); err != nil {
		return fmt.Errorf("read word filter generation: %w", err)
	}
	if !present {
		return nil
	}
	noSync := database.NoSync
	database.NoSync = false
	defer func() { database.NoSync = noSync }()
	if err := updateWordFilterGeneration(database, func(tx *bolt.Tx) error {
		if err := deleteWordFilterGeneration(tx, []byte(wordFilterGenerationBucket)); err != nil {
			return fmt.Errorf("delete word filter generation: %w", err)
		}
		return nil
	}); err != nil {
		return fmt.Errorf("commit word filter consumption: %w", err)
	}
	return nil
}
