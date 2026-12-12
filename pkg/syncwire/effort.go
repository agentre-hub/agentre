package syncwire

import "slices"

// reasoningEfforts 是思考力度的五档，由低到高。空串（不设置）不在其中：它是「没有这个值」，
// 不是一档。桌面端、agrctl 与 server 共用这一份词表，载荷形状不变，故不动 ContractVersion。
var reasoningEfforts = []string{"low", "medium", "high", "xhigh", "max"}

// ReasoningEfforts 返回五档思考力度（low, medium, high, xhigh, max，由低到高）的副本。
func ReasoningEfforts() []string { return slices.Clone(reasoningEfforts) }

// ValidReasoningEffort 报告 s 是否是五档之一。空串与未知值（含大小写、空格不符）都是 false；
// 要容忍「不设置」的调用方自己先判空串。
func ValidReasoningEffort(s string) bool { return slices.Contains(reasoningEfforts, s) }
