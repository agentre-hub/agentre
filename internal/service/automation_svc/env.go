package automation_svc

import (
	"encoding/json"
	"strings"

	"github.com/agentre-hub/agentre/internal/model/entity/automation_entity"
)

// parseEnv 解析落库的 env JSON；坏数据当成空数组（实体校验在保存时已经拦过）。
func parseEnv(raw string) []automation_entity.EnvVar {
	var out []automation_entity.EnvVar
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &out); err != nil {
		return nil
	}
	return out
}

func marshalEnv(env []automation_entity.EnvVar) string {
	if env == nil {
		env = []automation_entity.EnvVar{}
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return "[]"
	}
	return string(raw)
}

// mergeEnv 合并提交上来的 env 与已存的那份。密钥的值只存在执行设备上：
//
//   - 在执行设备上：交回占位符表示保留已存的值；交回空串表示清掉它（界面在缺值时
//     显示空）。占位符落到非密钥上时不回显、也不存 —— 值变成空。
//   - 不在执行设备上：密钥的值一概不保存、也不改，已存的那份照原样留着。
func mergeEnv(current []automation_entity.EnvVar, next []EnvVar, onExec bool) []automation_entity.EnvVar {
	stored := make(map[string]automation_entity.EnvVar, len(current))
	for _, env := range current {
		stored[env.Key] = env
	}
	out := make([]automation_entity.EnvVar, 0, len(next))
	for _, env := range next {
		key := strings.TrimSpace(env.Key)
		old, hasOld := stored[key]
		value := env.Value
		switch {
		case env.Secret && !onExec:
			value = ""
			if hasOld && old.Secret {
				value = old.Value
			}
		case env.Secret && value == readPlaceholder:
			value = ""
			if hasOld {
				value = old.Value
			}
		case !env.Secret && value == readPlaceholder:
			value = ""
		}
		out = append(out, automation_entity.EnvVar{Key: key, Value: value, Secret: env.Secret})
	}
	return out
}
