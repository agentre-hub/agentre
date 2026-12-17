package gitkit

import (
	"bytes"
	"context"
	"fmt"
	"strconv"
	"strings"
)

const zeroSHA = "0000000000000000000000000000000000000000"

// Heads 列出仓库中所有本地分支（refs/heads）。
func (r Repo) Heads(ctx context.Context) ([]Head, error) {
	res, err := r.run(ctx, runOpts{readOnly: true},
		"for-each-ref",
		// lstrip=2 而不是 short：分支与标签同名时 short 会写成 heads/<name>。
		"--format=%(HEAD)%00%(refname:lstrip=2)%00%(objectname)",
		"refs/heads",
	)
	if err != nil {
		return nil, err
	}
	if res.err != nil {
		if isNotARepoStderr(res.stderr) {
			return nil, &Error{Code: ErrCodeNotARepo, Detail: strings.TrimSpace(res.stderr)}
		}
		return nil, fmt.Errorf("git for-each-ref: %s", strings.TrimSpace(res.stderr))
	}

	raw := strings.TrimSuffix(string(res.stdout), "\n")
	if raw == "" {
		return nil, nil
	}
	lines := strings.Split(raw, "\n")
	heads := make([]Head, 0, len(lines))
	for _, line := range lines {
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "\x00", 3)
		if len(parts) != 3 {
			continue
		}
		heads = append(heads, Head{
			Current: parts[0] == "*",
			Name:    parts[1],
			SHA:     parts[2],
		})
	}
	return heads, nil
}

// Resolve 将任意引用、分支名或短 SHA 解析为完整的 40 位提交 SHA。
func (r Repo) Resolve(ctx context.Context, ref string) (string, error) {
	if err := validateRefArg(ref); err != nil {
		// 先确认不是非仓库错误，避免非仓库场景被误报为 ref_not_found。
		if ok, repoErr := r.isRepo(ctx); repoErr != nil {
			return "", repoErr
		} else if !ok {
			return "", &Error{Code: ErrCodeNotARepo, Detail: "not a git repository"}
		}
		return "", err
	}

	// 裸分支名优先按 refs/heads/ 解析：git 的消歧顺序里 refs/tags 先于 refs/heads，
	// 分支与同名标签并存时直接 rev-parse 会拿到标签。完整 SHA 与 refs/ 全名不走这一步。
	if !strings.HasPrefix(ref, "refs/") && !isFullHexSHA(ref) {
		br, brErr := r.run(ctx, runOpts{readOnly: true},
			"rev-parse", "--verify", "--quiet", "--end-of-options", "refs/heads/"+ref+"^{commit}",
		)
		if brErr != nil {
			return "", brErr
		}
		if br.err == nil {
			if sha := strings.TrimSpace(string(br.stdout)); sha != "" {
				return sha, nil
			}
		}
	}

	res, err := r.run(ctx, runOpts{readOnly: true},
		"rev-parse", "--verify", "--quiet", "--end-of-options", ref+"^{commit}",
	)
	if err != nil {
		return "", err
	}
	if res.err != nil {
		if isNotARepoStderr(res.stderr) {
			return "", &Error{Code: ErrCodeNotARepo, Detail: strings.TrimSpace(res.stderr)}
		}
		// --quiet 在非仓库目录下也可能不输出 stderr，补查一次 rev-parse --git-dir。
		if ok, repoErr := r.isRepo(ctx); repoErr != nil {
			return "", repoErr
		} else if !ok {
			return "", &Error{Code: ErrCodeNotARepo, Detail: "not a git repository"}
		}
		return "", &Error{Code: ErrCodeRefNotFound, Detail: fmt.Sprintf("ref %q not found", ref)}
	}
	sha := strings.TrimSpace(string(res.stdout))
	if sha == "" {
		return "", &Error{Code: ErrCodeRefNotFound, Detail: fmt.Sprintf("ref %q not found", ref)}
	}
	return sha, nil
}

// isFullHexSHA 判断 ref 是否是完整的 SHA-1 / SHA-256 十六进制串。
func isFullHexSHA(ref string) bool {
	if len(ref) != 40 && len(ref) != 64 {
		return false
	}
	for _, c := range ref {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return true
}

// Commits 返回 base..head 之间的提交列表，按最新在前排序，时间戳为 Unix 毫秒。
func (r Repo) Commits(ctx context.Context, base, head string) ([]Commit, error) {
	baseSHA, err := r.Resolve(ctx, base)
	if err != nil {
		return nil, err
	}
	headSHA, err := r.Resolve(ctx, head)
	if err != nil {
		return nil, err
	}

	res, err := r.run(ctx, runOpts{readOnly: true},
		"log", "-z",
		"--format=%H%x1f%s%x1f%an%x1f%at",
		baseSHA+".."+headSHA,
	)
	if err != nil {
		return nil, err
	}
	if res.err != nil {
		if isNotARepoStderr(res.stderr) {
			return nil, &Error{Code: ErrCodeNotARepo, Detail: strings.TrimSpace(res.stderr)}
		}
		return nil, fmt.Errorf("git log: %s", strings.TrimSpace(res.stderr))
	}

	if len(res.stdout) == 0 {
		return nil, nil
	}
	records := bytes.Split(res.stdout, []byte{0})
	commits := make([]Commit, 0, len(records))
	for _, rec := range records {
		if len(rec) == 0 {
			continue
		}
		parts := bytes.SplitN(rec, []byte{0x1f}, 4)
		if len(parts) != 4 {
			continue
		}
		sec, _ := strconv.ParseInt(string(parts[3]), 10, 64)
		commits = append(commits, Commit{
			SHA:     string(parts[0]),
			Subject: string(parts[1]),
			Author:  string(parts[2]),
			At:      sec * 1000,
		})
	}
	return commits, nil
}

type rawDiffEntry struct {
	oldMode string
	newMode string
	oldSHA  string
	newSHA  string
	status  string
	oldPath string
	path    string
}

type numstatEntry struct {
	added   int
	deleted int
	binary  bool
}

// Changes 计算 base 与 head 之间的文件变更列表。
// RangeMergeBase 模式下若两者无共同祖先，返回 ErrCodeRefNotFound（detail: "no merge base"）。
// 超过 3000 个文件时截断并置 Truncated=true。
func (r Repo) Changes(ctx context.Context, base, head string, mode RangeMode) (Range, error) {
	baseSHA, err := r.Resolve(ctx, base)
	if err != nil {
		return Range{}, err
	}
	headSHA, err := r.Resolve(ctx, head)
	if err != nil {
		return Range{}, err
	}

	fromSHA := baseSHA
	if mode == RangeMergeBase {
		mbRes, mbErr := r.run(ctx, runOpts{readOnly: true}, "merge-base", baseSHA, headSHA)
		if mbErr != nil {
			return Range{}, mbErr
		}
		if mbRes.err != nil {
			return Range{}, &Error{Code: ErrCodeRefNotFound, Detail: "no merge base"}
		}
		fromSHA = strings.TrimSpace(string(mbRes.stdout))
		if fromSHA == "" {
			return Range{}, &Error{Code: ErrCodeRefNotFound, Detail: "no merge base"}
		}
	}

	res, err := r.run(ctx, runOpts{readOnly: true},
		"diff",
		"--raw", "--numstat", "-z", "-M",
		"--no-abbrev", "--no-ext-diff", "--no-textconv",
		fromSHA, headSHA,
	)
	if err != nil {
		return Range{}, err
	}
	if res.err != nil {
		if isNotARepoStderr(res.stderr) {
			return Range{}, &Error{Code: ErrCodeNotARepo, Detail: strings.TrimSpace(res.stderr)}
		}
		return Range{}, fmt.Errorf("git diff: %s", strings.TrimSpace(res.stderr))
	}

	rawEntries, numEntries := parseRawAndNumstatZ(res.stdout)
	truncated := false
	if len(rawEntries) > maxChangesFiles {
		truncated = true
		rawEntries = rawEntries[:maxChangesFiles]
		if len(numEntries) > maxChangesFiles {
			numEntries = numEntries[:maxChangesFiles]
		}
	}

	// 批量查询保留条目的新旧 blob 大小，避免逐文件起子进程。
	sizeMap, err := r.batchBlobSizes(ctx, rawEntries)
	if err != nil {
		return Range{}, err
	}

	files := make([]FileChange, 0, len(rawEntries))
	for i, re := range rawEntries {
		fc := FileChange{
			Path:    re.path,
			OldPath: re.oldPath,
			Status:  re.status,
			OldSize: sizeMap[re.oldSHA],
			NewSize: sizeMap[re.newSHA],
		}
		if i < len(numEntries) {
			fc.Added = numEntries[i].added
			fc.Deleted = numEntries[i].deleted
			fc.Binary = numEntries[i].binary
		}
		files = append(files, fc)
	}

	return Range{
		MergeBase: fromSHA,
		Head:      headSHA,
		Files:     files,
		Truncated: truncated,
	}, nil
}

// parseRawAndNumstatZ 解析 `git diff --raw --numstat -z -M --no-abbrev` 的组合输出。
// git 先输出全部以 ':' 开头的 raw 条目，再按相同顺序输出全部 numstat 条目。
func parseRawAndNumstatZ(data []byte) ([]rawDiffEntry, []numstatEntry) {
	var raws []rawDiffEntry
	var nums []numstatEntry

	pos := 0
	// 第一段：--raw 条目
	for pos < len(data) && data[pos] == ':' {
		nul := bytes.IndexByte(data[pos:], 0)
		if nul < 0 {
			break
		}
		header := string(data[pos+1 : pos+nul])
		pos += nul + 1

		fields := strings.Fields(header)
		if len(fields) < 5 {
			break
		}
		statusCode := fields[4]
		if statusCode == "" {
			break
		}
		ch := statusCode[0]
		entry := rawDiffEntry{
			oldMode: fields[0],
			newMode: fields[1],
			oldSHA:  fields[2],
			newSHA:  fields[3],
		}
		switch ch {
		case 'R', 'C':
			oldP, next, ok := readNulString(data, pos)
			if !ok {
				return raws, nums
			}
			newP, next2, ok := readNulString(data, next)
			if !ok {
				return raws, nums
			}
			pos = next2
			entry.status = "R"
			entry.oldPath = oldP
			entry.path = newP
		default:
			p, next, ok := readNulString(data, pos)
			if !ok {
				return raws, nums
			}
			pos = next
			switch ch {
			case 'A':
				entry.status = "A"
			case 'D':
				entry.status = "D"
			default:
				// M、T（类型变更）统一归为 M。
				entry.status = "M"
			}
			entry.path = p
		}
		raws = append(raws, entry)
	}

	// 第二段：--numstat 条目
	for pos < len(data) {
		tab1 := bytes.IndexByte(data[pos:], '\t')
		if tab1 < 0 {
			break
		}
		addStr := string(data[pos : pos+tab1])
		pos += tab1 + 1

		tab2 := bytes.IndexByte(data[pos:], '\t')
		if tab2 < 0 {
			break
		}
		delStr := string(data[pos : pos+tab2])
		pos += tab2 + 1

		if pos >= len(data) {
			break
		}
		if data[pos] == 0 {
			// 重命名/复制格式：\x00<oldPath>\x00<newPath>\x00
			pos++
			_, next1, ok := readNulString(data, pos)
			if !ok {
				break
			}
			_, next2, ok := readNulString(data, next1)
			if !ok {
				break
			}
			pos = next2
		} else {
			_, next, ok := readNulString(data, pos)
			if !ok {
				break
			}
			pos = next
		}

		var ne numstatEntry
		if addStr == "-" && delStr == "-" {
			ne.binary = true
		} else {
			ne.added, _ = strconv.Atoi(addStr)
			ne.deleted, _ = strconv.Atoi(delStr)
		}
		nums = append(nums, ne)
	}
	return raws, nums
}

func readNulString(data []byte, pos int) (string, int, bool) {
	if pos >= len(data) {
		return "", pos, false
	}
	idx := bytes.IndexByte(data[pos:], 0)
	if idx < 0 {
		return "", pos, false
	}
	return string(data[pos : pos+idx]), pos + idx + 1, true
}

func (r Repo) batchBlobSizes(ctx context.Context, entries []rawDiffEntry) (map[string]int64, error) {
	sizes := make(map[string]int64)
	seen := make(map[string]struct{})
	var order []string
	var stdin bytes.Buffer

	addSHA := func(sha, mode string) {
		if sha == "" || sha == zeroSHA || mode == "160000" {
			return
		}
		if _, ok := seen[sha]; ok {
			return
		}
		seen[sha] = struct{}{}
		order = append(order, sha)
		stdin.WriteString(sha)
		stdin.WriteByte('\n')
	}

	for _, e := range entries {
		addSHA(e.oldSHA, e.oldMode)
		addSHA(e.newSHA, e.newMode)
	}
	if len(order) == 0 {
		return sizes, nil
	}

	res, err := r.run(ctx, runOpts{
		readOnly: true,
		stdin:    stdin.Bytes(),
	}, "cat-file", "--batch-check=%(objectsize)")
	if err != nil {
		return nil, err
	}
	if res.err != nil {
		return sizes, nil //nolint:nilerr // 大小只供界面展示，查不到就按未知处理，不让整个 diff 失败
	}

	lines := strings.Split(strings.TrimSuffix(string(res.stdout), "\n"), "\n")
	for i, sha := range order {
		if i >= len(lines) {
			break
		}
		if n, parseErr := strconv.ParseInt(strings.TrimSpace(lines[i]), 10, 64); parseErr == nil {
			sizes[sha] = n
		}
	}
	return sizes, nil
}

// FileAt 读取指定提交下的单个文件内容；超过 5 MiB 时不缓存内容并返回 exists=true, tooLarge=true。
func (r Repo) FileAt(ctx context.Context, commit, path string) ([]byte, bool, bool, error) {
	commitSHA, err := r.Resolve(ctx, commit)
	if err != nil {
		return nil, false, false, err
	}
	if err := validatePath(path); err != nil {
		return nil, false, false, err
	}

	// 先用 --batch-check -z 检查存在性、对象类型与字节大小，安全支持路径中的换行符与非 UTF-8 字节。
	spec := commitSHA + ":" + path
	checkRes, err := r.run(ctx, runOpts{
		readOnly: true,
		stdin:    append([]byte(spec), 0),
	}, "cat-file", "--batch-check=%(objecttype) %(objectsize)", "-z")
	if err != nil {
		return nil, false, false, err
	}
	if checkRes.err != nil {
		if isNotARepoStderr(checkRes.stderr) {
			return nil, false, false, &Error{Code: ErrCodeNotARepo, Detail: strings.TrimSpace(checkRes.stderr)}
		}
		return nil, false, false, fmt.Errorf("git cat-file check: %s", strings.TrimSpace(checkRes.stderr))
	}

	out := bytes.TrimSuffix(checkRes.stdout, []byte{0})
	if bytes.HasSuffix(out, []byte(" missing")) || len(out) == 0 {
		return nil, false, false, nil
	}
	fields := strings.Fields(string(out))
	if len(fields) < 2 || fields[0] != "blob" {
		return nil, false, false, nil
	}
	size, parseErr := strconv.ParseInt(fields[1], 10, 64)
	if parseErr != nil {
		return nil, false, false, fmt.Errorf("git cat-file size: %w", parseErr)
	}
	if size > maxFileAtBytes {
		return nil, true, true, nil
	}

	blobRes, err := r.run(ctx, runOpts{
		readOnly:  true,
		maxStdout: maxFileAtBytes + 1,
	}, "cat-file", "blob", spec)
	if err != nil {
		return nil, false, false, err
	}
	if blobRes.err != nil {
		return nil, false, false, fmt.Errorf("git cat-file blob: %s", strings.TrimSpace(blobRes.stderr))
	}
	if blobRes.stdoutTruncated || len(blobRes.stdout) > maxFileAtBytes {
		return nil, true, true, nil
	}
	return blobRes.stdout, true, false, nil
}
