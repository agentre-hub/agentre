package treecycle_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/agentre-hub/agentre/internal/pkg/treecycle"
)

type node struct {
	id     int64
	parent int64
}

func id(n node) int64     { return n.id }
func parent(n node) int64 { return n.parent }

// has 报告「把 selfID 挂到 startParentID 之下」会不会成环。
func has(all []node, startParentID, selfID int64) bool {
	return treecycle.Has(all, id, parent, startParentID, selfID)
}

func TestHas(t *testing.T) {
	t.Run("Given 一条直的父链, When 挂到链尾之下, Then 不成环", func(t *testing.T) {
		// 1 ← 2 ← 3：把 9 挂到 3 之下，往上走 3→2→1→根，碰不到 9。
		all := []node{{1, 0}, {2, 1}, {3, 2}}
		assert.False(t, has(all, 3, 9))
	})

	t.Run("Given 目标是自己的父节点, When 挂载, Then 成环", func(t *testing.T) {
		// 把 1 挂到 2 之下：2 的父就是 1，往上一步就撞上自己。
		all := []node{{1, 0}, {2, 1}}
		assert.True(t, has(all, 2, 1))
	})

	t.Run("Given 目标是自己的孙节点, When 挂载, Then 成环", func(t *testing.T) {
		// 把 1 挂到 3 之下：3→2→1，撞上自己。
		all := []node{{1, 0}, {2, 1}, {3, 2}}
		assert.True(t, has(all, 3, 1))
	})

	t.Run("Given 父 id 指向自己, When 挂载, Then 成环", func(t *testing.T) {
		all := []node{{1, 1}}
		assert.True(t, has(all, 1, 1))
	})

	t.Run("Given 历史数据里已有不经过自己的环, When 挂到环上, Then 不让这次挂载背锅", func(t *testing.T) {
		// 2 ↔ 3 是从同步带回的坏环，与 selfID=9 无关：走到重复的就该停，返回 false。
		all := []node{{1, 0}, {2, 3}, {3, 2}}
		assert.False(t, has(all, 2, 9))
	})

	t.Run("Given 父节点不在集合里, When 挂载, Then 不成环", func(t *testing.T) {
		all := []node{{1, 0}}
		assert.False(t, has(all, 42, 9))
	})

	t.Run("Given 父 id 为根, When 挂载, Then 不成环", func(t *testing.T) {
		all := []node{{1, 0}}
		assert.False(t, has(all, 0, 1))
	})
}
