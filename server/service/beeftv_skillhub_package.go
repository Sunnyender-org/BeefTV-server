package service

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"mime"
	"path"
	"sort"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

type skillHubPackage struct {
	Archive                    []byte
	Files                      []SkillHubFile
	ContentHash, ArchiveSHA256 string
	SkillMarkdown              string
}

func skillHubSecretFileName(base string) bool {
	low := strings.ToLower(base)
	switch low {
	case ".env", "credentials.json", "tokens.json", "secrets.json", "auth.json",
		"id_rsa", "id_ed25519", "id_dsa", "id_ecdsa":
		return true
	}
	if strings.HasPrefix(low, ".env.") || strings.Contains(low, "private_key") {
		return true
	}
	switch path.Ext(low) {
	case ".pem", ".key", ".p12", ".pfx", ".jks", ".keystore":
		return true
	}
	return false
}

func parseSkillHubPackage(raw []byte) (skillHubPackage, error) {
	fail := func(message string) (skillHubPackage, error) {
		return skillHubPackage{}, hubError(422, "invalid_package", message)
	}
	if int64(len(raw)) > SkillHubMaxArchiveBytes {
		return fail("ZIP超过100 MiB")
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		return fail("请上传有效ZIP文件")
	}
	files := map[string][]byte{}
	names := map[string]bool{}
	var total int64
	for _, f := range zr.File {
		name := f.Name
		if (!f.Mode().IsRegular() && !f.FileInfo().IsDir()) || f.Flags&1 != 0 {
			return fail("不支持加密文件或链接")
		}
		if !utf8.ValidString(name) || len(name) > 512 || strings.Contains(name, "\\") || strings.HasPrefix(name, "/") || strings.Contains(name, ":") || strings.IndexFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
			return fail("ZIP路径不安全")
		}
		parts := strings.Split(strings.TrimSuffix(name, "/"), "/")
		for _, p := range parts {
			if p == ".." || p == "." || p == "" {
				return fail("ZIP路径越界")
			}
		}
		ignored := false
		for i, p := range parts {
			if p == "__MACOSX" || strings.EqualFold(p, "node_modules") {
				ignored = true
				break
			}
			if strings.HasPrefix(p, ".") {
				isLeafFile := !f.FileInfo().IsDir() && i == len(parts)-1
				low := strings.ToLower(p)
				if !isLeafFile || (low != ".env" && !strings.HasPrefix(low, ".env.")) {
					ignored = true
					break
				}
			}
		}
		if ignored || f.FileInfo().IsDir() {
			continue
		}
		if skillHubSecretFileName(parts[len(parts)-1]) {
			return fail("包内疑似包含私密配置文件，请先移除")
		}
		low := strings.ToLower(name)
		if names[low] {
			return fail("ZIP含重复或大小写冲突文件")
		}
		names[low] = true
		r, e := f.Open()
		if e != nil {
			return fail("无法读取ZIP文件")
		}
		remaining := SkillHubMaxExpandedBytes - total
		b, e := io.ReadAll(io.LimitReader(r, remaining+1))
		closeErr := r.Close()
		if e != nil || closeErr != nil {
			return fail("包内文件解压失败")
		}
		total += int64(len(b))
		if total > SkillHubMaxExpandedBytes {
			return fail("解压后超过200 MiB")
		}
		if skillHubCredentialLiteral(string(b)) {
			return fail("包内疑似包含私钥，请先移除")
		}
		files[name] = b
	}
	if len(files) == 0 {
		return fail("ZIP不含技能文件")
	}
	if files["SKILL.md"] == nil {
		prefix := ""
		for name := range files {
			part, _, ok := strings.Cut(name, "/")
			if !ok {
				return fail("缺少SKILL.md")
			}
			if prefix == "" {
				prefix = part
			} else if prefix != part {
				return fail("缺少根目录SKILL.md")
			}
		}
		normalized := map[string][]byte{}
		for name, b := range files {
			normalized[strings.TrimPrefix(name, prefix+"/")] = b
		}
		files = normalized
	}
	markdown := files["SKILL.md"]
	if len(markdown) == 0 {
		return fail("缺少SKILL.md")
	}
	if !utf8.Valid(markdown) {
		return fail("SKILL.md必须为UTF-8")
	}
	s := strings.ReplaceAll(string(markdown), "\r\n", "\n")
	if !strings.HasPrefix(s, "---\n") {
		return fail("SKILL.md需要name和description元信息")
	}
	fm, _, ok := strings.Cut(s[4:], "\n---")
	if !ok {
		return fail("SKILL.md元信息未闭合")
	}
	var meta struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}
	if yaml.Unmarshal([]byte(fm), &meta) != nil || strings.TrimSpace(meta.Name) == "" || strings.TrimSpace(meta.Description) == "" || utf8.RuneCountInString(meta.Name) > 80 || utf8.RuneCountInString(meta.Description) > SkillHubMaxDescriptionRunes {
		return fail("SKILL.md缺少name或description")
	}
	paths := make([]string, 0, len(files))
	for name := range files {
		paths = append(paths, name)
	}
	sort.Strings(paths)
	hash := sha256.New()
	var out bytes.Buffer
	zw := zip.NewWriter(&out)
	manifest := []SkillHubFile{}
	for _, name := range paths {
		b := files[name]
		hash.Write([]byte(name))
		hash.Write([]byte{0})
		hash.Write(b)
		hash.Write([]byte{0})
		header := &zip.FileHeader{Name: name, Method: zip.Deflate}
		header.SetMode(0o600)
		w, e := zw.CreateHeader(header)
		if e != nil {
			return skillHubPackage{}, e
		}
		if _, e = w.Write(b); e != nil {
			return skillHubPackage{}, e
		}
		mt := mime.TypeByExtension(path.Ext(name))
		if mt == "" {
			mt = "application/octet-stream"
		}
		manifest = append(manifest, SkillHubFile{name, hubHash(b), int64(len(b)), mt})
	}
	if err := zw.Close(); err != nil {
		return skillHubPackage{}, err
	}
	archive := out.Bytes()
	if int64(len(archive)) > SkillHubMaxArchiveBytes {
		return fail("规范化ZIP超过100 MiB")
	}
	return skillHubPackage{archive, manifest, hex.EncodeToString(hash.Sum(nil)), hubHash(archive), string(markdown)}, nil
}
