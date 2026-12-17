package review

import (
	"bytes"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ── 附件与完成清单的上限常量（桌面端、服务端与 CLI 共用） ───────────────────

const (
	MaxAttachmentBytes    = 25 * 1024 * 1024 // 单个附件上限 25 MiB
	MaxRoundAttachments   = 50               // 单轮最多 50 个附件
	MaxCommentAttachments = 10               // 单条评论 / 整体意见最多 10 个附件
	MaxChecklistItems     = 100              // 单轮完成清单最多 100 条
	MaxTextAnchorBytes    = 1 * 1024 * 1024  // 按行评论的 UTF-8 文本上限 1 MiB
	MaxNoteBytes          = 256 * 1024       // 交付说明上限 256 KiB
	MaxBodyBytes          = 64 * 1024        // 评论 / 整体意见正文上限 64 KiB
	MaxChecklistTextBytes = 8 * 1024         // 清单条目的说明 / 原因上限 8 KiB
	MaxNameBytes          = 255              // 附件名、清单标题上限
	MaxTitleRunes         = 500              // 审阅标题上限（字符数，与服务端发起接口一致）

	AttachmentIDLen       = 12 // 附件短标识：sha256 前 12 位小写十六进制
	MinAttachmentIDPrefix = 8  // 附件短标识解析的最短唯一前缀长度
)

// ── 锚点、清单状态、标记与变更词表 ──────────────────────────────────────────

const (
	AnchorCode      = "code"
	AnchorNoteLine  = "note_line"
	AnchorFileLine  = "file_line"
	AnchorImage     = "image"
	AnchorFile      = "file"
	AnchorChecklist = "checklist"
)

const (
	ItemDone    = "done"
	ItemPartial = "partial"
	ItemSkipped = "skipped"
)

const (
	EvidenceAttachment = "attachment"
	EvidenceFile       = "file"
	EvidenceCommit     = "commit"
)

const (
	MarkNone     = ""
	MarkApproved = "approved"
	MarkChanges  = "changes"
)

const (
	ChangeNone      = ""
	ChangeAdded     = "added"
	ChangeModified  = "modified"
	ChangeUpdated   = "updated"
	ChangeRemoved   = "removed"
	ChangeUnchanged = "unchanged"
)

// ── 交付物数据结构 ──────────────────────────────────────────────────────────

// Attachment 是交付物或评论里的一条附件引用（不含字节内容）。
type Attachment struct {
	SHA256 string
	Name   string
	MIME   string
	Size   int64
	Width  int
	Height int
}

// Evidence 是完成清单条目的一条依据引用（附件名、改动文件路径或提交哈希）。
type Evidence struct {
	Kind  string // attachment | file | commit
	Ref   string
	Label string
}

// ChecklistItem 是某一轮交付物里的单条完成清单项。
type ChecklistItem struct {
	ID       string
	Title    string
	Note     string
	State    string // done | partial | skipped
	Reason   string
	Evidence []Evidence
}

// Deliverables 描述发起或请求重审时提交的非代码交付物改动。
type Deliverables struct {
	Note              string
	Attachments       []Attachment
	RemoveAttachments []string
	Checklist         []ChecklistItem
	ChecklistSet      bool // true 表示替换整份清单；false 表示沿用上一轮
}

// RoundState 是上一轮的附件清单与完成清单，用于计算下一轮增量与变更判定。
type RoundState struct {
	Attachments []Attachment
	Checklist   []ChecklistItem
}

// ManifestDiffEntry 表示前后两轮附件清单里单个附件的变化。
type ManifestDiffEntry struct {
	Attachment Attachment
	Prev       *Attachment
	Change     string // added | modified | removed | unchanged
}

// RoundChecklist 表示某一轮的完成清单快照（用于 ChecklistView 跨轮计算）。
type RoundChecklist struct {
	Round int
	Items []ChecklistItem
}

// Mark 表示某个审阅者在某一轮对单条清单项的标记。
type Mark struct {
	Round            int
	ItemID           string
	ActorKind        string
	ActorAgentSyncID string
	Mark             string // approved | changes | ""
	Draft            bool
}

// ChecklistItemView 是面向审阅者的单条完成清单视图。
type ChecklistItemView struct {
	Item          ChecklistItem
	Change        string         // added | updated | removed | ""
	Previous      *ChecklistItem // 上一轮的版本（仅 updated / removed 时非 nil）
	PublishedMark string         // 当前审阅者的已发布标记（含跨轮沿用的认可）
	DraftMark     *string        // 当前审阅者的草稿标记（nil=无草稿；&""=显式清除）
	EffectiveMark string         // 生效标记（草稿覆盖已发布，空串草稿清除）
	KeptApproved  bool           // 由更早轮次的认可沿用而来且内容未变、未被草稿覆盖
	OtherMarks    []Mark         // 其他审阅者在本轮已发布的标记
}

// ── 附件清单与差异 ──────────────────────────────────────────────────────────

// NextManifest 根据上一轮的附件清单与本轮的增改删，计算本轮完整附件清单并报告是否发生变化。
// 同名附件按名字替换，相同 SHA256 视为未变更；删除不存在的名字返回 ErrNotFound。
func NextManifest(prev []Attachment, change Deliverables) ([]Attachment, bool, error) {
	addByName := make(map[string]Attachment, len(change.Attachments))
	addOrder := make([]string, 0, len(change.Attachments))
	for _, a := range change.Attachments {
		if err := validateAttachment(a); err != nil {
			return nil, false, err
		}
		name := strings.TrimSpace(a.Name)
		a.Name = name
		if _, dup := addByName[name]; dup {
			return nil, false, &Error{Code: ErrInvalidInput.Code, Detail: "duplicate attachment name: " + name}
		}
		addByName[name] = a
		addOrder = append(addOrder, name)
	}

	prevNames := make(map[string]struct{}, len(prev))
	for _, p := range prev {
		prevNames[p.Name] = struct{}{}
	}

	removeSet := make(map[string]struct{}, len(change.RemoveAttachments))
	for _, raw := range change.RemoveAttachments {
		name := strings.TrimSpace(raw)
		if name == "" {
			return nil, false, &Error{Code: ErrInvalidInput.Code, Detail: "empty attachment name to remove"}
		}
		if _, dup := removeSet[name]; dup {
			return nil, false, &Error{Code: ErrInvalidInput.Code, Detail: "duplicate attachment removal: " + name}
		}
		if _, exists := prevNames[name]; !exists {
			return nil, false, &Error{Code: ErrNotFound.Code, Detail: "attachment not found: " + name}
		}
		if _, alsoAdded := addByName[name]; alsoAdded {
			return nil, false, &Error{Code: ErrInvalidInput.Code, Detail: "attachment both added and removed: " + name}
		}
		removeSet[name] = struct{}{}
	}

	next := make([]Attachment, 0, len(prev)+len(change.Attachments))
	seen := make(map[string]struct{}, len(prev)+len(change.Attachments))
	changed := false

	for _, p := range prev {
		if _, removed := removeSet[p.Name]; removed {
			changed = true
			continue
		}
		if replacement, ok := addByName[p.Name]; ok {
			seen[p.Name] = struct{}{}
			if !strings.EqualFold(p.SHA256, replacement.SHA256) {
				changed = true
				next = append(next, replacement)
			} else {
				// 同名且字节哈希一致视为未变更，保留原记录。
				next = append(next, p)
			}
			continue
		}
		seen[p.Name] = struct{}{}
		next = append(next, p)
	}

	for _, name := range addOrder {
		if _, ok := seen[name]; ok {
			continue
		}
		changed = true
		next = append(next, addByName[name])
	}

	if len(next) > MaxRoundAttachments {
		return nil, false, &Error{Code: ErrTooMany.Code, Detail: fmt.Sprintf("attachments exceed %d", MaxRoundAttachments)}
	}
	return next, changed, nil
}

// ManifestDiff 比较前后两轮附件清单，按「当前轮顺序 + 被移除项」返回差异。
func ManifestDiff(prev, cur []Attachment) []ManifestDiffEntry {
	prevByName := make(map[string]Attachment, len(prev))
	for _, p := range prev {
		prevByName[p.Name] = p
	}
	curNames := make(map[string]struct{}, len(cur))
	out := make([]ManifestDiffEntry, 0, len(cur)+len(prev))
	for _, c := range cur {
		curNames[c.Name] = struct{}{}
		if p, ok := prevByName[c.Name]; ok {
			prevCopy := p
			ch := ChangeUnchanged
			if !strings.EqualFold(p.SHA256, c.SHA256) {
				ch = ChangeModified
			}
			out = append(out, ManifestDiffEntry{Attachment: c, Prev: &prevCopy, Change: ch})
		} else {
			out = append(out, ManifestDiffEntry{Attachment: c, Change: ChangeAdded})
		}
	}
	for _, p := range prev {
		if _, ok := curNames[p.Name]; ok {
			continue
		}
		prevCopy := p
		out = append(out, ManifestDiffEntry{Attachment: p, Prev: &prevCopy, Change: ChangeRemoved})
	}
	return out
}

// ── 完成清单解析与跨轮视图 ──────────────────────────────────────────────────

// NextChecklist 根据上一轮清单与本轮变更，计算本轮完整清单并报告是否发生变化。
// ChecklistSet 为 false 时原样沿用上一轮；为 true 时替换整份清单，并按 ID 或标题复用上一轮 ID。
// 新条目的编号带上轮次（「轮次-序号」）：更早一轮拿掉的条目仍有讨论挂在旧编号上，编号不能再发给别人。
func NextChecklist(prev []ChecklistItem, change Deliverables, round int) ([]ChecklistItem, bool, error) {
	if !change.ChecklistSet {
		return cloneChecklist(prev), false, nil
	}
	if len(change.Checklist) > MaxChecklistItems {
		return nil, false, &Error{Code: ErrTooMany.Code, Detail: fmt.Sprintf("checklist items exceed %d", MaxChecklistItems)}
	}

	prevByTitle := make(map[string]string, len(prev))
	reservedIDs := make(map[string]struct{}, len(prev)+len(change.Checklist))
	for _, p := range prev {
		prevByTitle[strings.TrimSpace(p.Title)] = p.ID
		if p.ID != "" {
			reservedIDs[p.ID] = struct{}{}
		}
	}

	titles := make(map[string]struct{}, len(change.Checklist))
	usedIDs := make(map[string]struct{}, len(change.Checklist))
	next := make([]ChecklistItem, len(change.Checklist))

	// 第一遍：校验内容并登记显式传入的 ID。
	for i, raw := range change.Checklist {
		title := strings.TrimSpace(raw.Title)
		if title == "" {
			return nil, false, &Error{Code: ErrInvalidInput.Code, Detail: "checklist item title is required"}
		}
		if _, dup := titles[title]; dup {
			return nil, false, &Error{Code: ErrInvalidInput.Code, Detail: "duplicate checklist item title: " + title}
		}
		titles[title] = struct{}{}
		if !singleLineName(title) {
			return nil, false, &Error{Code: ErrInvalidInput.Code, Detail: "checklist item title must be a single line of at most 255 bytes"}
		}
		if len(raw.Note) > MaxChecklistTextBytes || len(raw.Reason) > MaxChecklistTextBytes {
			return nil, false, &Error{Code: ErrTooLarge.Code, Detail: "checklist item text exceeds 8 KiB: " + title}
		}

		if err := validateChecklistState(raw.State, raw.Reason); err != nil {
			return nil, false, err
		}
		for _, ev := range raw.Evidence {
			if err := validateEvidence(ev); err != nil {
				return nil, false, err
			}
		}

		id := strings.TrimSpace(raw.ID)
		if id != "" {
			if !checklistIDPattern.MatchString(id) {
				return nil, false, &Error{Code: ErrInvalidInput.Code, Detail: "invalid checklist item id: " + id}
			}
			if _, dup := usedIDs[id]; dup {
				return nil, false, &Error{Code: ErrInvalidInput.Code, Detail: "duplicate checklist item id: " + id}
			}
			usedIDs[id] = struct{}{}
			reservedIDs[id] = struct{}{}
		}

		next[i] = ChecklistItem{
			ID:       id,
			Title:    title,
			Note:     raw.Note,
			State:    raw.State,
			Reason:   raw.Reason,
			Evidence: slices.Clone(raw.Evidence),
		}
	}

	// 第二遍：未指定 ID 的条目按标题复用上一轮 ID，否则生成不冲突的确定性 ID。
	seq := 1
	for i := range next {
		if next[i].ID != "" {
			continue
		}
		if prevID, ok := prevByTitle[next[i].Title]; ok && prevID != "" {
			if _, taken := usedIDs[prevID]; !taken {
				next[i].ID = prevID
				usedIDs[prevID] = struct{}{}
				continue
			}
		}
		for {
			candidate := fmt.Sprintf("%d-%d", round, seq)
			seq++
			if _, taken := reservedIDs[candidate]; !taken {
				next[i].ID = candidate
				usedIDs[candidate] = struct{}{}
				reservedIDs[candidate] = struct{}{}
				break
			}
		}
	}

	changed := !checklistSlicesEqual(prev, next)
	return next, changed, nil
}

// ChecklistView 计算面向指定审阅者的完成清单视图：
//   - 与上一轮相比的变化（added / updated / removed / ""）及上一轮内容；
//   - 跨轮认可沿用（仅当 title/note/state/reason/evidence 全未变时沿用，「要改」在下一轮清空）；
//   - 本轮草稿覆盖已发布标记，空串草稿显式清除；
//   - 其他审阅者的标记严格隔离在 OtherMarks，不混入当前审阅者的标记。
func ChecklistView(rounds []RoundChecklist, marks []Mark, actor Actor) []ChecklistItemView {
	if len(rounds) == 0 {
		return nil
	}
	ordered := slices.Clone(rounds)
	slices.SortFunc(ordered, func(a, b RoundChecklist) int {
		return a.Round - b.Round
	})

	cur := ordered[len(ordered)-1]
	var prevByID map[string]ChecklistItem
	var prevItems []ChecklistItem
	if len(ordered) >= 2 {
		prevItems = ordered[len(ordered)-2].Items
		prevByID = make(map[string]ChecklistItem, len(prevItems))
		for _, it := range prevItems {
			prevByID[it.ID] = it
		}
	}

	// 按轮次建表，便于回溯历史轮次的条目内容。
	roundItems := make([]map[string]ChecklistItem, len(ordered))
	for i, r := range ordered {
		m := make(map[string]ChecklistItem, len(r.Items))
		for _, it := range r.Items {
			m[it.ID] = it
		}
		roundItems[i] = m
	}

	views := make([]ChecklistItemView, 0, len(cur.Items)+len(prevItems))
	curIDs := make(map[string]struct{}, len(cur.Items))

	for _, it := range cur.Items {
		curIDs[it.ID] = struct{}{}
		v := ChecklistItemView{Item: cloneChecklistItem(it)}

		if prevByID != nil {
			if p, ok := prevByID[it.ID]; ok {
				if !checklistItemContentEqual(p, it) {
					prevCopy := cloneChecklistItem(p)
					v.Change = ChangeUpdated
					v.Previous = &prevCopy
				}
			} else {
				v.Change = ChangeAdded
			}
		}

		// 查找当前审阅者本轮已发布标记与草稿标记，以及其他审阅者本轮已发布标记。
		for _, m := range marks {
			if m.Round != cur.Round || m.ItemID != it.ID {
				continue
			}
			if sameMarkActor(m, actor) {
				if m.Draft {
					d := m.Mark
					v.DraftMark = &d
				} else if m.Mark != MarkNone {
					v.PublishedMark = m.Mark
				}
			} else if !m.Draft && m.Mark != MarkNone {
				v.OtherMarks = append(v.OtherMarks, m)
			}
		}

		// 本轮尚未发布标记时，向前回溯连续内容未变的轮次以沿用「认可」。
		if v.PublishedMark == MarkNone {
			for idx := len(ordered) - 2; idx >= 0; idx-- {
				older, ok := roundItems[idx][it.ID]
				if !ok || !checklistItemContentEqual(older, it) {
					break
				}
				found := findPublishedMark(marks, ordered[idx].Round, it.ID, actor)
				if found == MarkApproved {
					v.PublishedMark = MarkApproved
					v.KeptApproved = true
					break
				}
				if found == MarkChanges {
					// 「要改」在下一轮清空，也不越过它去沿用更早轮次的「认可」。
					break
				}
			}
		}

		// 草稿覆盖已发布；空串草稿显式清除。
		if v.DraftMark != nil {
			v.EffectiveMark = *v.DraftMark
			if *v.DraftMark != MarkApproved || !v.KeptApproved {
				v.KeptApproved = false
			}
		} else {
			v.EffectiveMark = v.PublishedMark
		}

		views = append(views, v)
	}

	// 追加上一轮有但本轮已拿掉的条目。
	for _, p := range prevItems {
		if _, ok := curIDs[p.ID]; ok {
			continue
		}
		prevCopy := cloneChecklistItem(p)
		views = append(views, ChecklistItemView{
			Item:     cloneChecklistItem(p),
			Change:   ChangeRemoved,
			Previous: &prevCopy,
		})
	}

	return views
}

// ── 纯辅助函数：文本可锚定判断与附件短标识 ──────────────────────────────────

// IsTextAnchorable 报告一份附件能否按行评论：非已知二进制或只能下载的 MIME、体积不超过 1 MiB、
// 不含 NUL 字节且为合法 UTF-8。
func IsTextAnchorable(mime string, data []byte) bool {
	baseMIME := strings.TrimSpace(strings.ToLower(mime))
	if idx := strings.IndexByte(baseMIME, ';'); idx >= 0 {
		baseMIME = strings.TrimSpace(baseMIME[:idx])
	}
	if isBinaryMIME(baseMIME) {
		return false
	}
	if len(data) > MaxTextAnchorBytes {
		return false
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return false
	}
	return utf8.Valid(data)
}

func isBinaryMIME(mime string) bool {
	if mime == "" {
		return false
	}
	for _, prefix := range []string{"image/", "audio/", "video/", "font/"} {
		if strings.HasPrefix(mime, prefix) {
			return true
		}
	}
	switch mime {
	case "application/pdf", "application/zip", "application/gzip", "application/x-tar", "application/wasm":
		return true
	// HTML 等可带脚本的类型只能下载，不按纯文本行评论（与界面的分类一致）。
	case "text/html", "application/xhtml+xml":
		return true
	}
	return false
}

// AttachmentID 返回用于 CLI 与消息展示的附件短标识（sha256 前 12 位小写十六进制）。
func AttachmentID(sha256 string) string {
	s := strings.ToLower(strings.TrimSpace(sha256))
	if len(s) <= AttachmentIDLen {
		return s
	}
	return s[:AttachmentIDLen]
}

// ResolveAttachmentID 在候选附件列表中按精确哈希或不少于 8 位的唯一前缀解析附件引用，
// 不区分大小写。
func ResolveAttachmentID(list []Attachment, ref string) (Attachment, error) {
	ref = strings.ToLower(strings.TrimSpace(ref))
	if ref == "" {
		return Attachment{}, ErrNotFound
	}
	for _, a := range list {
		if strings.ToLower(a.SHA256) == ref {
			return a, nil
		}
	}
	if len(ref) < MinAttachmentIDPrefix {
		return Attachment{}, &Error{Code: ErrNotFound.Code, Detail: ref}
	}
	var matched Attachment
	matchedSHA := ""
	for _, a := range list {
		sha := strings.ToLower(a.SHA256)
		if !strings.HasPrefix(sha, ref) {
			continue
		}
		if matchedSHA == "" {
			matched = a
			matchedSHA = sha
			continue
		}
		if matchedSHA != sha {
			return Attachment{}, &Error{Code: ErrAmbiguousID.Code, Detail: ref}
		}
	}
	if matchedSHA == "" {
		return Attachment{}, &Error{Code: ErrNotFound.Code, Detail: ref}
	}
	return matched, nil
}

// ── 内部校验与比较工具 ──────────────────────────────────────────────────────

var (
	sha256Pattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
	// 编号要能写进 `--mark <编号>=approved`，不能带等号、空白或引号。
	checklistIDPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
)

// singleLineName 报告 s 能否当名字用：合法 UTF-8、不含控制字符、不超长。名字会出现在发给
// agent 的消息行首，换行会让后半截看起来像消息本身的内容。
func singleLineName(s string) bool {
	return len(s) <= MaxNameBytes && utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}

func validateAttachment(a Attachment) error {
	if strings.TrimSpace(a.Name) == "" {
		return &Error{Code: ErrInvalidInput.Code, Detail: "attachment name is required"}
	}
	if name := strings.TrimSpace(a.Name); !singleLineName(name) || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return &Error{Code: ErrInvalidInput.Code, Detail: "invalid attachment name"}
	}
	if !sha256Pattern.MatchString(a.SHA256) {
		return &Error{Code: ErrInvalidInput.Code, Detail: "attachment sha256 must be 64 lowercase hex digits"}
	}
	if a.Size < 0 {
		return &Error{Code: ErrInvalidInput.Code, Detail: "attachment size must be non-negative"}
	}
	if a.Size > MaxAttachmentBytes {
		return &Error{Code: ErrTooLarge.Code, Detail: "attachment exceeds 25 MiB"}
	}
	return nil
}

func validateChecklistState(state, reason string) error {
	switch state {
	case ItemDone:
		return nil
	case ItemPartial, ItemSkipped:
		if strings.TrimSpace(reason) == "" {
			return ErrNeedsReason
		}
		return nil
	default:
		return &Error{Code: ErrInvalidInput.Code, Detail: "invalid checklist item state"}
	}
}

func validateEvidence(ev Evidence) error {
	switch ev.Kind {
	case EvidenceAttachment, EvidenceFile, EvidenceCommit:
	default:
		return &Error{Code: ErrInvalidInput.Code, Detail: "invalid evidence kind"}
	}
	if strings.TrimSpace(ev.Ref) == "" {
		return &Error{Code: ErrInvalidInput.Code, Detail: "evidence ref is required"}
	}
	return nil
}

func checklistItemContentEqual(a, b ChecklistItem) bool {
	if a.Title != b.Title || a.Note != b.Note || a.State != b.State || a.Reason != b.Reason {
		return false
	}
	return slices.Equal(a.Evidence, b.Evidence)
}

func checklistSlicesEqual(a, b []ChecklistItem) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].ID != b[i].ID || !checklistItemContentEqual(a[i], b[i]) {
			return false
		}
	}
	return true
}

func cloneChecklistItem(it ChecklistItem) ChecklistItem {
	it.Evidence = slices.Clone(it.Evidence)
	return it
}

func cloneChecklist(items []ChecklistItem) []ChecklistItem {
	if len(items) == 0 {
		return nil
	}
	out := make([]ChecklistItem, len(items))
	for i, it := range items {
		out[i] = cloneChecklistItem(it)
	}
	return out
}

func sameMarkActor(m Mark, a Actor) bool {
	if m.ActorKind != a.Kind {
		return false
	}
	if a.Kind == ActorAgent {
		return m.ActorAgentSyncID == a.AgentSyncID
	}
	return true
}

func findPublishedMark(marks []Mark, round int, itemID string, actor Actor) string {
	for _, m := range marks {
		if !m.Draft && m.Round == round && m.ItemID == itemID && sameMarkActor(m, actor) {
			return m.Mark
		}
	}
	return MarkNone
}
