package web

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

type inspection struct {
	Materials []material
	Pairings  []pairing
	Batches   []*inspectionBatch
}

type material struct {
	Attempt, Kind, Filename, Relative string
	Position                          int
	Status                            string
}

type pairing struct {
	Attempt, Heading, Alignment, Audio, Timestamp string
	Position                                      int
	Lesson                                        int64
	Synced                                        bool
	Track                                         *material
}

type inspectionBatch struct {
	StartedAt string
	Files     []*material
	Rows      []*pairing
}

// mediaStatus checks only file presence. Never serve bytes or accept a client
// supplied filename. Skip directories, path traversal and every symlink.
func mediaStatus(root, relative, filename string) string {
	const unknown = "未检查"
	if root == "" || filename == "" || !filepath.IsAbs(root) || !fs.ValidPath(relative) ||
		!filepath.IsLocal(relative) || strings.Contains(relative, "\\") ||
		filepath.Base(relative) != filename || relative == "." {
		return unknown
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return unknown
	}
	path := root
	for _, segment := range strings.Split(relative, "/") {
		if strings.HasPrefix(segment, ".") {
			return unknown
		}
		path = filepath.Join(path, segment)
		info, err = os.Lstat(path)
		if os.IsNotExist(err) {
			return "文件缺失"
		}
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return unknown
		}
	}
	if !info.Mode().IsRegular() {
		return unknown
	}
	if info.Size() == 0 {
		return "空文件"
	}
	return "文件存在"
}

func (p *page) inspect(root string) {
	type key struct {
		attempt  string
		position int
	}
	synced := make(map[int64]bool)
	for _, l := range p.Lessons {
		synced[l.ID] = true
	}
	batches := make(map[string]*inspectionBatch)
	for _, u := range p.History {
		batches[u.ID] = &inspectionBatch{StartedAt: u.StartedAt}
	}
	tracks := make(map[key]*material)
	for i := range p.Materials {
		m := &p.Materials[i]
		b := batches[m.Attempt]
		if b == nil {
			continue
		}
		if strings.ContainsAny(m.Filename, "/\\:\r\n?#") || strings.HasPrefix(m.Filename, ".") {
			m.Filename = ""
		}
		m.Status = mediaStatus(root, m.Relative, m.Filename)
		m.Relative = ""
		if m.Kind == "audio" {
			tracks[key{m.Attempt, m.Position}] = m
		} else {
			b.Files = append(b.Files, m)
		}
	}
	for i := range p.Pairings {
		row := &p.Pairings[i]
		if b := batches[row.Attempt]; b != nil {
			row.Synced = synced[row.Lesson]
			row.Track = tracks[key{row.Attempt, row.Position}]
			b.Rows = append(b.Rows, row)
		}
	}
	for _, u := range p.History {
		b := batches[u.ID]
		if len(b.Files)+len(b.Rows) > 0 {
			p.Batches = append(p.Batches, b)
		}
	}
}

func (c pairing) AlignmentLabel() string {
	switch c.Alignment {
	case "matched":
		return "标签匹配"
	case "ordered":
		return "按顺序配对"
	case "review":
		return "需核对顺序或标题"
	default:
		return "对应关系未知"
	}
}

func (c pairing) TimestampLabel() string {
	switch c.Timestamp {
	case "requested":
		return "已请求"
	case "generated":
		return "已生成"
	case "pending":
		return "尚未请求"
	case "failed":
		return "请求失败"
	case "uncertain":
		return "请求结果待核对"
	default:
		return "时间戳未知"
	}
}

func (c pairing) AudioLabel() string {
	switch c.Audio {
	case "confirmed":
		return "上传已确认"
	case "pending":
		return "待上传"
	case "uncertain":
		return "上传待核对"
	default:
		return "音频状态未知"
	}
}
