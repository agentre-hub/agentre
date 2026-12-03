package llm_provider_entity

import (
	"sync"
	"testing"

	"gorm.io/gorm/schema"
)

// Given 供应商 key 只住钥匙串，When 按实体读写 llm_providers，
// Then APIKey 不映射到任何列——漏写一处排除也不会把 key 写进 SQLite。
func TestLLMProvider_APIKeyIsNotMappedToAColumn(t *testing.T) {
	s, err := schema.Parse(&LLMProvider{}, &sync.Map{}, schema.NamingStrategy{})
	if err != nil {
		t.Fatalf("schema.Parse() error = %v", err)
	}
	if _, mapped := s.FieldsByDBName["api_key"]; mapped {
		t.Fatal("LLMProvider maps APIKey to the api_key column, want it ignored by GORM")
	}
	if _, mapped := s.FieldsByDBName["provider_key"]; !mapped {
		t.Fatal("provider_key is not mapped; the check above proves nothing")
	}
}
