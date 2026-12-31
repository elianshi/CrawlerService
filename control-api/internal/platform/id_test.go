package platform

import (
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNewID_PrefixAndULID(t *testing.T) {
	re := regexp.MustCompile(`^[a-z]+_[0-9A-HJKMNP-TV-Z]{26}$`)
	for _, prefix := range []string{"an", "pl", "ev", "req"} {
		id := NewID(prefix)
		assert.True(t, re.MatchString(id), "id %q 应匹配 %s_ + 26 位 ULID", id, prefix)
		assert.True(t, ValidPrefix(prefix))
	}
	assert.False(t, ValidPrefix("xx"))
	assert.False(t, ValidPrefix(""))
}

func TestNewID_MonotonicWithinMillisecond(t *testing.T) {
	// 同一毫秒内生成的 ID 应单调递增（字符串序即时间序）。
	ids := make([]string, 50)
	for i := range ids {
		ids[i] = NewID("an")
	}
	for i := 1; i < len(ids); i++ {
		require.Greater(t, ids[i], ids[i-1], "ID %d 应大于 %d", i, i-1)
	}
}

func TestNewID_EmptyPrefix(t *testing.T) {
	id := NewID("")
	assert.Len(t, id, 26)
}
