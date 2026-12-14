package guard_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"

	"github.com/agentre-hub/agentre/pkg/wire/agentrewire"
	"github.com/agentre-hub/agentre/pkg/wire/wirelimits"
)

// 这组用例守的是 Ctl 审阅契约的**线路形状**:字段一个不少地活过二进制与 protojson
// 两种编码,动作 oneof 的每一条分支都能原样回来,附件分块的最大一块装得下一帧。
//
// 为什么值得钉:两个执行者(桌面端与 agentre-server)分属两个 module,各自照着
// 同一份 schema 生成代码;少一个字段、JSON 名换个写法,编译期两边都绿,只有运行时
// 才会发现「清单的认可标记丢了」或「图片上的评论点漂了」。

// fullCtlAttachment 是带满字段的附件引用(图片才有宽高)。
func fullCtlAttachment() *agentrewire.CtlAttachment {
	return &agentrewire.CtlAttachment{
		Id:     "0123456789ab",
		Sha256: strings.Repeat("ab", 32),
		Name:   "截图.png",
		Mime:   "image/png",
		Size:   2048,
		Width:  1280,
		Height: 720,
	}
}

// fullCtlChecklistItem 是带满字段的完成清单条目,含一条依据。
func fullCtlChecklistItem() *agentrewire.CtlReviewChecklistItem {
	return &agentrewire.CtlReviewChecklistItem{
		Id:     "item-1",
		Title:  "把 diff 渲染出来",
		Note:   "统一视图与并排视图都能切换",
		State:  "done",
		Reason: "部分完成时要写原因",
		Evidence: []*agentrewire.CtlReviewChecklistEvidence{{
			Kind:  "attachment",
			Ref:   "截图.png",
			Label: "并排视图",
		}},
		Change:       "updated",
		Mark:         "approved",
		KeptApproved: true,
	}
}

// fullCtlReviewComment 是带满字段的一条评论(附件最多十条,这里一条足够覆盖形状)。
func fullCtlReviewComment(thread string) *agentrewire.CtlReviewComment {
	return &agentrewire.CtlReviewComment{
		Id:               "comment-1",
		ThreadId:         thread,
		ActorKind:        "agent",
		ActorAgentSyncId: "agent-1",
		ActorName:        "审阅者",
		Body:             "这一行在基线里没有对应的错误处理",
		Attachments:      []*agentrewire.CtlAttachment{fullCtlAttachment()},
		CreatedAt:        1700000000123,
	}
}

// fullCtlReview 把 CtlReview 的每一个字段都填上非零值。
func fullCtlReview() *agentrewire.CtlReview {
	return &agentrewire.CtlReview{
		Id:            "review-1",
		ShortId:       "0123abcd",
		Number:        7,
		Project:       &agentrewire.CtlReviewProject{Id: "project-1", Name: "agentre"},
		Title:         "审阅模块",
		SourceBranch:  "feat/review",
		BaseBranch:    "main",
		Status:        "pending",
		Round:         2,
		HeadSha:       "head-sha",
		ApprovedHead:  "approved-head",
		MergedSha:     "merged-sha",
		MergeMethod:   "squash",
		UpstreamState: "pushed",
		UpstreamError: "上游拒绝了推送",
		Origin: &agentrewire.CtlReviewOrigin{
			Kind:              "session",
			AgentSyncId:       "agent-origin",
			AgentName:         "交付人",
			Conversation:      "conversation-origin",
			Title:             "交付会话",
			DeviceFingerprint: "sha256:origin-device",
		},
		Reviewers: []*agentrewire.CtlReviewReviewer{{
			Kind:              "agent",
			AgentSyncId:       "agent-reviewer",
			AgentName:         "审阅者",
			Conversation:      "conversation-reviewer",
			DeviceFingerprint: "sha256:reviewer-device",
			Verdict:           "changes",
			VerdictRound:      2,
		}},
		Host:  &agentrewire.CtlReviewHost{Kind: "machine", DeviceFingerprint: "sha256:host-device", Path: "/srv/agentre"},
		Issue: &agentrewire.CtlReviewIssue{Id: "issue-1", Title: "审阅模块", Stage: "review"},
		Rounds: []*agentrewire.CtlReviewRound{{
			Round:   2,
			HeadSha: "round-head",
			BaseSha: "round-base",
			Commits: []*agentrewire.CtlReviewCommit{{Sha: "commit-sha", Subject: "把审阅做出来"}},
			At:      1700000000000,
			Note:    "这一轮的交付说明",
			Attachments: []*agentrewire.CtlAttachment{
				fullCtlAttachment(),
			},
			Checklist: []*agentrewire.CtlReviewChecklistItem{fullCtlChecklistItem()},
		}},
		Activities: []*agentrewire.CtlReviewActivity{{
			Id:               "activity-1",
			Kind:             "submitted",
			ActorKind:        "user",
			ActorAgentSyncId: "agent-actor",
			ActorName:        "我",
			At:               1700000000456,
			Round:            2,
			HeadSha:          "activity-head",
			BaseSha:          "activity-base",
			Commits:          []*agentrewire.CtlReviewCommit{{Sha: "activity-commit", Subject: "提交标题"}},
			Verdict:          "changes",
			CommentCount:     3,
			Summary:          "整体意见",
			FixAgentSyncId:   "agent-fix",
			MergeMethod:      "merge",
			MergedSha:        "activity-merged",
			Ok:               true,
			Reason:           "原因",
			Attachments:      []*agentrewire.CtlAttachment{fullCtlAttachment()},
			ToAgentSyncId:    "agent-invited",
			ToAgentName:      "请来的审阅者",
		}},
		Threads: []*agentrewire.CtlReviewThread{{
			Id:               "thread-1",
			Round:            2,
			Anchor:           "image",
			Path:             "截图.png",
			Side:             "source",
			StartLine:        12,
			EndLine:          14,
			Snippet:          "被评论的那几行",
			Resolved:         true,
			Draft:            true,
			Comments:         []*agentrewire.CtlReviewComment{fullCtlReviewComment("thread-1")},
			CreatedAt:        1700000000789,
			UpdatedAt:        1700000000900,
			AttachmentSha256: strings.Repeat("cd", 32),
			X:                12.5,
			Y:                87.25,
			ItemId:           "item-1",
		}},
		Comments:  []*agentrewire.CtlReviewComment{fullCtlReviewComment("")},
		CreatedAt: 1700000000000,
		UpdatedAt: 1700000001000,
	}
}

// roundTripBothWays 让消息过一遍二进制与一遍 protojson,两次都必须逐字段相等。
func roundTripBothWays(t *testing.T, message proto.Message) {
	t.Helper()

	binary, err := proto.Marshal(message)
	require.NoError(t, err)
	fromBinary := message.ProtoReflect().New().Interface()
	require.NoError(t, proto.Unmarshal(binary, fromBinary))
	require.True(t, proto.Equal(message, fromBinary), "二进制编码丢了字段:\nwant %v\ngot  %v", message, fromBinary)

	// protojson 用 DiscardUnknown 读回自己写出的 JSON:执行者之间的线上格式就是它。
	text, err := protojson.Marshal(message)
	require.NoError(t, err)
	fromJSON := message.ProtoReflect().New().Interface()
	require.NoError(t, protojson.Unmarshal(text, fromJSON))
	require.True(t, proto.Equal(message, fromJSON), "protojson 编码丢了字段:\nwant %v\ngot  %v\njson %s", message, fromJSON, text)
}

// Given 一条每个字段都有值的审阅,
// When  过一遍二进制与 protojson,
// Then  两种编码都原样还原它 —— 新加的清单标记、附件、评论点与多位审阅者一个都不能丢。
func TestCtlReview_GivenEveryFieldIsSet_ThenBothEncodingsRestoreIt(t *testing.T) {
	t.Parallel()

	review := fullCtlReview()
	roundTripBothWays(t, review)

	// JSON 名是跨进程契约(protojson camelCase):改名不报错,只让另一个执行者读不到。
	text, err := protojson.Marshal(review)
	require.NoError(t, err)
	for _, key := range []string{
		`"shortId"`, `"sourceBranch"`, `"approvedHead"`, `"upstreamState"`,
		`"reviewers"`, `"verdictRound"`, `"comments"`,
		`"keptApproved"`, `"attachmentSha256"`,
		`"toAgentSyncId"`, `"toAgentName"`, `"itemId"`,
	} {
		require.Contains(t, string(text), key, "protojson 里没有 %s", key)
	}
	// 交付说明属于轮次,审阅本身不再有 description;审阅者从单个变成多位。
	require.NotContains(t, string(text), `"description"`)
	require.NotContains(t, string(text), `"reviewer"`)
}

// Given 审阅动作 oneof 的每一条分支都带着自己的全部字段,
// When  过一遍二进制与 protojson,
// Then  分支本身与它的字段都原样回来;而 oneof 的成员数必须与用例数一致 ——
// 新加一条动作却没有对应往返用例时这里会红。
func TestCtlReviewAction_GivenEveryArmIsSet_ThenEachArmSurvivesBothEncodings(t *testing.T) {
	t.Parallel()

	actions := map[string]*agentrewire.CtlReviewAction{
		"create": {Ref: "review-1", Action: &agentrewire.CtlReviewAction_Create{
			Create: &agentrewire.CtlReviewCreateAction{Review: fullCtlReview()},
		}},
		"ready": {Ref: "review-1", Action: &agentrewire.CtlReviewAction_Ready{
			Ready: &agentrewire.CtlReviewReadyAction{
				HeadSha:           "ready-head",
				BaseSha:           "ready-base",
				Commits:           []*agentrewire.CtlReviewCommit{{Sha: "ready-commit", Subject: "新提交"}},
				Note:              "这一轮的交付说明",
				Attachments:       []*agentrewire.CtlAttachment{fullCtlAttachment()},
				RemoveAttachments: []string{"旧截图.png"},
				Checklist:         []*agentrewire.CtlReviewChecklistItem{fullCtlChecklistItem()},
				ChecklistSet:      true,
			},
		}},
		"submit": {Ref: "review-1", Action: &agentrewire.CtlReviewAction_Submit{
			Submit: &agentrewire.CtlReviewSubmitAction{
				Verdict:     "changes",
				Summary:     "整体意见",
				FixAgent:    "agent-fix",
				Attachments: []*agentrewire.CtlAttachment{fullCtlAttachment()},
				ViewedRound: 2,
			},
		}},
		"close": {Ref: "review-1", Action: &agentrewire.CtlReviewAction_Close{
			Close: &agentrewire.CtlReviewCloseAction{},
		}},
		"reopen": {Ref: "review-1", Action: &agentrewire.CtlReviewAction_Reopen{
			Reopen: &agentrewire.CtlReviewReopenAction{},
		}},
		"merge": {Ref: "review-1", Action: &agentrewire.CtlReviewAction_Merge{
			Merge: &agentrewire.CtlReviewMergeAction{Method: "squash", MergedSha: "merged-sha"},
		}},
		"open_thread": {Ref: "review-1", Action: &agentrewire.CtlReviewAction_OpenThread{
			OpenThread: &agentrewire.CtlReviewOpenThreadAction{
				Anchor:      "image",
				Path:        "截图.png",
				Side:        "source",
				StartLine:   3,
				EndLine:     5,
				X:           42.5,
				Y:           13.75,
				Item:        "item-1",
				Body:        "这里的点没对上",
				Snippet:     "被评论的那几行",
				Attachments: []*agentrewire.CtlAttachment{fullCtlAttachment()},
			},
		}},
		"reply": {Ref: "review-1", Action: &agentrewire.CtlReviewAction_Reply{
			Reply: &agentrewire.CtlReviewReplyAction{
				Thread:      "thread-1",
				Body:        "改好了",
				Attachments: []*agentrewire.CtlAttachment{fullCtlAttachment()},
			},
		}},
		"comment": {Ref: "review-1", Action: &agentrewire.CtlReviewAction_Comment{
			Comment: &agentrewire.CtlReviewCommentAction{
				Body:        "概览上的一条普通评论",
				Attachments: []*agentrewire.CtlAttachment{fullCtlAttachment()},
			},
		}},
		"resolve": {Ref: "review-1", Action: &agentrewire.CtlReviewAction_Resolve{
			Resolve: &agentrewire.CtlReviewResolveAction{Thread: "thread-1", Resolved: true},
		}},
		"mark": {Ref: "review-1", Action: &agentrewire.CtlReviewAction_Mark{
			Mark: &agentrewire.CtlReviewMarkAction{Item: "item-1", Mark: "changes"},
		}},
		"link_conversation": {Ref: "review-1", Action: &agentrewire.CtlReviewAction_LinkConversation{
			LinkConversation: &agentrewire.CtlReviewLinkConversationAction{
				Role:              "reviewer",
				AgentSyncId:       "agent-reviewer",
				Conversation:      "conversation-reviewer",
				DeviceFingerprint: "sha256:reviewer-device",
			},
		}},
	}

	for name, action := range actions {
		t.Run(name, func(t *testing.T) {
			roundTripBothWays(t, action)
		})
	}

	message := agentrewire.File_agentre_wire_wire_proto.Messages().ByName("CtlReviewAction")
	require.NotNil(t, message, "CtlReviewAction descriptor is missing")
	oneof := message.Oneofs().ByName(protoreflect.Name("action"))
	require.NotNil(t, oneof, "CtlReviewAction 必须只有 action 这一个 oneof")
	require.Equal(t, len(actions), oneof.Fields().Len(),
		"CtlReviewAction 的分支数变了:每一条都要有上面的往返用例")

	// 只属于动作、不属于资源的字段也要有稳定的 JSON 名:它们同样是跨进程契约。
	text, err := protojson.Marshal(actions["ready"])
	require.NoError(t, err)
	for _, key := range []string{`"removeAttachments"`, `"checklistSet"`} {
		require.Contains(t, string(text), key, "ready 动作的 protojson 里没有 %s", key)
	}
	text, err = protojson.Marshal(actions["submit"])
	require.NoError(t, err)
	require.Contains(t, string(text), `"viewedRound"`, "submit 动作的 protojson 里没有 viewedRound")
}

// Given 附件内容以 512 KiB 分块传输,
// When  一块正好 512 KiB 的 data 与它的元数据一起编码,
// Then  二进制与 protojson 都原样回来,且这一帧仍远小于载荷上限 ——
// 超限的后果不是「这一块没送到」,而是整条物理连接被拆掉。
func TestCtlAttachmentPut_GivenAChunkAtTheLimit_ThenItRoundTripsInsideOneFrame(t *testing.T) {
	t.Parallel()

	require.Equal(t, int64(512<<10), wirelimits.CtlAttachmentChunkBytes,
		"分块大小是 C4 里写死的 512 KiB,协议与执行者必须同源")

	chunk := bytes.Repeat([]byte{0x5a}, int(wirelimits.CtlAttachmentChunkBytes))
	put := &agentrewire.CtlAttachmentPut{
		UploadId: "upload-1",
		Name:     "报告.pdf",
		Mime:     "application/pdf",
		Size:     int64(len(chunk)) * 2,
		Sha256:   strings.Repeat("ef", 32),
		Offset:   int64(len(chunk)),
		Data:     chunk,
	}

	roundTripBothWays(t, put)

	frame, err := proto.Marshal(put)
	require.NoError(t, err)
	require.Less(t, int64(len(frame)), wirelimits.MaxPayloadBytes,
		"一块满额附件分块装不下一帧,超限会拆掉整条物理连接")

	// 分块经 protojson(bytes → base64)上行到账号服务端,膨胀 4/3 之后仍要留在
	// 服务端 1 MiB 的 ctl 请求体上限之内。
	text, err := protojson.Marshal(put)
	require.NoError(t, err)
	require.Less(t, len(text), 1<<20, "一块满额附件分块 base64 之后超出了账号服务端的 ctl 请求体上限")

	// 两个分支都挂在 CtlRequest / CtlResponse 的 oneof 上,执行者据此分派。
	roundTripBothWays(t, &agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_AttachmentPut{AttachmentPut: put},
	})
	roundTripBothWays(t, &agentrewire.CtlResponse{
		Result: &agentrewire.CtlResponse_AttachmentPut{AttachmentPut: &agentrewire.CtlAttachmentPutResponse{
			UploadId:   "upload-1",
			Received:   int64(len(chunk)),
			Attachment: fullCtlAttachment(),
		}},
	})
}

// Given 下载一个附件的一段,
// When  取回响应过一遍两种编码,
// Then  attachment / data / eof 三个字段都原样回来,且分支挂在 CtlRequest 与 CtlResponse 上。
func TestCtlAttachmentGet_GivenAnOffset_ThenTheChunkAndEOFSurviveBothEncodings(t *testing.T) {
	t.Parallel()

	get := &agentrewire.CtlAttachmentGet{Ref: "0123456789ab", Offset: 512 << 10}
	roundTripBothWays(t, get)

	response := &agentrewire.CtlAttachmentGetResponse{
		Attachment: fullCtlAttachment(),
		Data:       bytes.Repeat([]byte{0x01}, 1024),
		Eof:        true,
	}
	roundTripBothWays(t, response)

	roundTripBothWays(t, &agentrewire.CtlRequest{
		Op: &agentrewire.CtlRequest_AttachmentGet{AttachmentGet: get},
	})
	roundTripBothWays(t, &agentrewire.CtlResponse{
		Result: &agentrewire.CtlResponse_AttachmentGet{AttachmentGet: response},
	})
}
