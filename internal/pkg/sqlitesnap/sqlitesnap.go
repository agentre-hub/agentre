// Package sqlitesnap 给「这一段操作不改库」「两个副本最终一致」这类断言提供库快照与对比。
//
// bootstrap 的「启动后不改库」与 daemon 的「两个实例落同一份」两组用例原本各抄了一份
// 逐字相同的快照/对比实现（三对函数，共 ~105 行）。快照怎么取、怎么比，与是哪个组件在
// 用无关，只该有一份；这是测试专用的支撑代码，和 protorpctest 一样放在 internal/pkg 下。
package sqlitesnap

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"gorm.io/gorm"
)

// Snapshot 是一份库的快照：schema 对象（表 / 索引 / 视图的建法）与每张表的全部行。
type Snapshot struct {
	schema []string
	rows   map[string][]string
}

// Take 读 sqlite_master 与每张表的全部行。行按 rowid 排序，null 记成 "<null>",
// BLOB 按字符串读——目的只是「同样的操作前后是否一致」，不是还原数据。
func Take(t *testing.T, gormDB *gorm.DB) Snapshot {
	t.Helper()
	var objects []struct {
		Type string `gorm:"column:type"`
		Name string `gorm:"column:name"`
		SQL  string `gorm:"column:sql"`
	}
	if err := gormDB.Raw(`SELECT type, name, COALESCE(sql, '') AS sql FROM sqlite_master
WHERE name NOT LIKE 'sqlite_%' ORDER BY type, name`).Scan(&objects).Error; err != nil {
		t.Fatalf("read sqlite_master: %v", err)
	}
	snap := Snapshot{rows: map[string][]string{}}
	for _, object := range objects {
		snap.schema = append(snap.schema, object.Type+" "+object.Name+": "+object.SQL)
		if object.Type == "table" {
			snap.rows[object.Name] = selectAllRows(t, gormDB, object.Name)
		}
	}
	return snap
}

// Diff 交回两份快照的差异，按 schema 顺序与表名字典序输出，供断言直接打印。
func Diff(before, after Snapshot) []string {
	var out []string
	if len(before.schema) != len(after.schema) {
		out = append(out, fmt.Sprintf("schema object count %d -> %d", len(before.schema), len(after.schema)))
	}
	for i := 0; i < len(before.schema) && i < len(after.schema); i++ {
		if before.schema[i] != after.schema[i] {
			out = append(out, fmt.Sprintf("schema %q -> %q", before.schema[i], after.schema[i]))
		}
	}
	names := make([]string, 0, len(before.rows)+len(after.rows))
	seen := map[string]struct{}{}
	for name := range before.rows {
		seen[name] = struct{}{}
		names = append(names, name)
	}
	for name := range after.rows {
		if _, ok := seen[name]; !ok {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	for _, name := range names {
		want, wantOK := before.rows[name]
		got, gotOK := after.rows[name]
		if !wantOK || !gotOK {
			out = append(out, fmt.Sprintf("table %s present %t -> %t", name, wantOK, gotOK))
			continue
		}
		if strings.Join(want, "\n") != strings.Join(got, "\n") {
			out = append(out, fmt.Sprintf("table %s rows %v -> %v", name, want, got))
		}
	}
	return out
}

func selectAllRows(t *testing.T, gormDB *gorm.DB, table string) []string {
	t.Helper()
	rows, err := gormDB.Raw(`SELECT * FROM "` + table + `" ORDER BY rowid`).Rows()
	if err != nil {
		t.Fatalf("select %s: %v", table, err)
	}
	defer func() { _ = rows.Close() }()
	columns, err := rows.Columns()
	if err != nil {
		t.Fatalf("columns of %s: %v", table, err)
	}
	var out []string
	for rows.Next() {
		values := make([]any, len(columns))
		targets := make([]any, len(columns))
		for i := range values {
			targets[i] = &values[i]
		}
		if err := rows.Scan(targets...); err != nil {
			t.Fatalf("scan %s: %v", table, err)
		}
		cells := make([]string, len(columns))
		for i, value := range values {
			switch v := value.(type) {
			case nil:
				cells[i] = "<null>"
			case []byte:
				cells[i] = string(v)
			default:
				cells[i] = fmt.Sprint(v)
			}
		}
		out = append(out, strings.Join(cells, "|"))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate %s: %v", table, err)
	}
	return out
}
