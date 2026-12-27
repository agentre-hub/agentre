package syncwire

import "slices"

// 应用面板的默认位置（AppPanel.DefaultSlot），即共享包 agentre-ui 的 SlotId。
const (
	AppPanelSlotRightTop    = "rightTop"
	AppPanelSlotRightBottom = "rightBottom"
	AppPanelSlotBottomLeft  = "bottomLeft"
	AppPanelSlotBottomRight = "bottomRight"
)

// 应用可以声明的浏览器权限（AppPanel.Permissions）。取值就是内嵌框 allow 属性里的名字；
// 剪贴板的读与写在浏览器里是两项权限，所以也分开声明。
const (
	AppPanelClipboardRead  = "clipboard-read"
	AppPanelClipboardWrite = "clipboard-write"
	AppPanelFullscreen     = "fullscreen"
)

var (
	appPanelSlots       = []string{AppPanelSlotRightTop, AppPanelSlotRightBottom, AppPanelSlotBottomLeft, AppPanelSlotBottomRight}
	appPanelPermissions = []string{AppPanelClipboardRead, AppPanelClipboardWrite, AppPanelFullscreen}
)

// AppPanelSlots 返回默认位置的全部取值。
func AppPanelSlots() []string { return slices.Clone(appPanelSlots) }

// AppPanelPermissions 返回浏览器权限的全部取值。
func AppPanelPermissions() []string { return slices.Clone(appPanelPermissions) }

// AppPanel 是应用放到对话右侧时的样子，来自清单的 panel；没写的项已经填上默认值。
type AppPanel struct {
	// DefaultSlot 取 AppPanelSlot* 之一。
	DefaultSlot string `json:"default_slot"`
	// Follow 是「跟随会话所在设备」的默认值，用户可以改成固定一台设备；对网页应用没有意义。
	Follow bool `json:"follow"`
	// Permissions 取 AppPanelClipboard* / AppPanelFullscreen；空表示不给额外权限。
	Permissions []string `json:"permissions,omitempty"`
}

// DefaultAppPanel 是没有声明 panel 的应用的面板。
func DefaultAppPanel() AppPanel {
	return AppPanel{DefaultSlot: AppPanelSlotRightTop, Follow: true}
}
