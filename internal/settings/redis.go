package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/redis/go-redis/v9"
)

// settingsKey is the key under which the settings JSON is stored.
const settingsKey = "mangalibdownloader:settings"

// RedisStore persists settings in valkey/redis.
type RedisStore struct {
	client *redis.Client
	key    string
}

// NewRedisStore creates a store backed by the given client. The caller
// owns the client (Ping is done by the constructor of the caller).
func NewRedisStore(client *redis.Client) *RedisStore {
	return &RedisStore{client: client, key: settingsKey}
}

// Get loads the settings from valkey.
func (s *RedisStore) Get(ctx context.Context) (Values, error) {
	data, err := s.client.Get(ctx, s.key).Bytes()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return Values{}, ErrNotFound
		}
		return Values{}, err
	}
	var v Values
	if err := json.Unmarshal(data, &v); err != nil {
		return Values{}, fmt.Errorf("parsing settings: %w", err)
	}
	return v, nil
}

// Set writes the settings to valkey.
func (s *RedisStore) Set(ctx context.Context, v Values) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.client.Set(ctx, s.key, data, 0).Err()
}
