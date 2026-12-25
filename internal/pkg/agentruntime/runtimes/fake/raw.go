package fake

// RawDirectivePrefix 触发「原样输出」接缝:e2e-raw:<text>。
// 把冒号后的文本作为回复正文流式输出,不附加前缀、不转义,让端到端测试自己决定要显示的标记。
const RawDirectivePrefix = "e2e-raw:"
