// Package treecycle 判断「把某个节点挂到某个父节点之下会不会成环」。
//
// 部门、Agent、项目三层都是同一张父子表：一条记录带自增 id 和一个父 id。三个服务
// 原本各写了一份同样的往上走边判环的实现，判法只该有一份——尤其是「数据里可能已经
// 有环，环又不经过自己」这条历史数据的处理，写三遍就有三处漂移的机会。
package treecycle

// Has 报告把 selfID 挂到 startParentID 之下是否会成环。
//
// id / parent 把一条记录映射到它的自增 id 与父 id（父 id 为 0 表示根）。
// 走到 selfID 即成环；走到数据里已有的环（不经过 selfID）则按「不会因为这次挂载
// 新增环」返回 false —— 历史同步数据里的坏环不该反过来拦住用户的这次操作。
func Has[T any](all []T, id, parent func(T) int64, startParentID, selfID int64) bool {
	index := make(map[int64]T, len(all))
	for _, row := range all {
		index[id(row)] = row
	}
	seen := make(map[int64]struct{}, len(all))
	cur := startParentID
	for cur > 0 {
		if cur == selfID {
			return true
		}
		if _, ok := seen[cur]; ok {
			return false
		}
		seen[cur] = struct{}{}
		next, ok := index[cur]
		if !ok {
			return false
		}
		cur = parent(next)
	}
	return false
}
