package port_forward_entity

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestPortForward_TableName 钉住表名——迁移与仓储都按这个名字操作同一张表。
func TestPortForward_TableName(t *testing.T) {
	assert.Equal(t, "port_forwards", (&PortForward{}).TableName())
}

// TestPortForward_Fields 钉住 gorm 列名标注：port / name / enabled /
// createtime / updatetime / target / insecure 七个业务列，加上自增主键 id。
func TestPortForward_Fields(t *testing.T) {
	tp := reflect.TypeOf(PortForward{})
	wantColumns := map[string]string{
		"ID":         "id",
		"Port":       "port",
		"Name":       "name",
		"Enabled":    "enabled",
		"Target":     "target",
		"Insecure":   "insecure",
		"Createtime": "createtime",
		"Updatetime": "updatetime",
	}
	for field, column := range wantColumns {
		f, ok := tp.FieldByName(field)
		assert.True(t, ok, "field %s must exist on PortForward", field)
		assert.Contains(t, f.Tag.Get("gorm"), "column:"+column, "field %s must map to column %s", field, column)
	}
}
