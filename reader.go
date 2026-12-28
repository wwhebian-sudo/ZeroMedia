package main

import (
	"archive/zip"
	"encoding/xml"
	"html"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	bookExts = map[string]bool{
		".txt": true, ".md": true, ".epub": true,
	}
	reHTMLTag  = regexp.MustCompile(`(?s)<(script|style)[^>]*>.*?</(script|style)>|<[^>]+>`)
	reSpaces   = regexp.MustCompile(`[ \t\r]+`)
	reMultiNL  = regexp.MustCompile(`\n{3,}`)
	reMDPrefix = regexp.MustCompile(`(?m)^#{1,6}\s+`)
	reChapter  = regexp.MustCompile(`^\s*(第[零一二三四五六七八九十百千万0-9]+[章节回卷部]|Chapter\s+[0-9]+|CHAPTER\s+[0-9]+)`)
)

type BookChapter struct {
	Title string
	Page  int
}

func IsBookFile(name string) bool {
	return bookExts[strings.ToLower(filepath.Ext(name))]
}

func LoadBookText(path string) (string, error) {
	ext := strings.ToLower(filepath.Ext(path))
	if ext == ".epub" {
		return extractEPUBText(path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	txt := DecodeTextAuto(data)
	txt = strings.ReplaceAll(txt, "\r\n", "\n")
	txt = strings.ReplaceAll(txt, "\r", "\n")
	if ext == ".md" {
		txt = reMDPrefix.ReplaceAllString(txt, "")
		txt = strings.ReplaceAll(txt, "**", "")
	}
	txt = reMultiNL.ReplaceAllString(txt, "\n\n")
	return strings.TrimSpace(txt), nil
}

func extractEPUBText(path string) (string, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return "", err
	}
	defer zr.Close()

	files := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		files[strings.ReplaceAll(f.Name, "\\", "/")] = f
	}

	readZip := func(name string) ([]byte, bool) {
		f, ok := files[name]
		if !ok {
			return nil, false
		}
		rc, err := f.Open()
		if err != nil {
			return nil, false
		}
		defer rc.Close()
		b, err := io.ReadAll(rc)
		return b, err == nil
	}

	var ordered []string
	var tocTitles []string
	if contData, ok := readZip("META-INF/container.xml"); ok {
		var cont struct {
			Rootfiles []struct {
				FullPath string `xml:"full-path,attr"`
			} `xml:"rootfiles>rootfile"`
		}
		if xml.Unmarshal(contData, &cont) == nil && len(cont.Rootfiles) > 0 {
			opfPath := cont.Rootfiles[0].FullPath
			opfDir := filepath.ToSlash(filepath.Dir(opfPath))
			if opfDir == "." {
				opfDir = ""
			}
			if opfData, ok := readZip(opfPath); ok {
				var opf struct {
					Manifest []struct {
						ID         string `xml:"id,attr"`
						Href       string `xml:"href,attr"`
						Type       string `xml:"media-type,attr"`
						Properties string `xml:"properties,attr"`
					} `xml:"manifest>item"`
					Spine struct {
						Toc   string `xml:"toc,attr"`
						Items []struct {
							IDRef string `xml:"idref,attr"`
						} `xml:"itemref"`
					} `xml:"spine"`
				}
				if xml.Unmarshal(opfData, &opf) == nil {
					hrefByID := map[string]string{}
					ncxHref := ""
					navHref := ""
					for _, m := range opf.Manifest {
						hrefByID[m.ID] = m.Href
						if m.ID == opf.Spine.Toc || strings.Contains(m.Type, "dtbncx") {
							ncxHref = m.Href
						}
						if strings.Contains(m.Properties, "nav") {
							navHref = m.Href
						}
					}
					resolve := func(href string) string {
						if i := strings.Index(href, "#"); i >= 0 {
							href = href[:i]
						}
						if opfDir != "" {
							return filepath.ToSlash(filepath.Clean(opfDir + "/" + href))
						}
						return filepath.ToSlash(filepath.Clean(href))
					}
					// Extract native EPUB TOC titles (EPUB2 toc.ncx or EPUB3 nav.xhtml)
					if ncxHref != "" {
						if nd, ok := readZip(resolve(ncxHref)); ok {
							var ncx struct {
								Points []struct {
									Label string `xml:"navLabel>text"`
								} `xml:"navMap>navPoint"`
							}
							if xml.Unmarshal(nd, &ncx) == nil {
								for _, np := range ncx.Points {
									if t := strings.TrimSpace(np.Label); t != "" {
										tocTitles = append(tocTitles, t)
									}
								}
							}
						}
					}
					if len(tocTitles) == 0 && navHref != "" {
						if nd, ok := readZip(resolve(navHref)); ok {
							reA := regexp.MustCompile(`(?s)<a[^>]*>(.*?)</a>`)
							for _, m := range reA.FindAllStringSubmatch(string(nd), 200) {
								t := strings.TrimSpace(html.UnescapeString(reHTMLTag.ReplaceAllString(m[1], "")))
								if t != "" && len([]rune(t)) <= 40 {
									tocTitles = append(tocTitles, t)
								}
							}
						}
					}
					for _, sp := range opf.Spine.Items {
						href := hrefByID[sp.IDRef]
						if href == "" {
							continue
						}
						ordered = append(ordered, resolve(href))
					}
				}
			}
		}
	}
	_ = tocTitles

	// Fallback: any xhtml/html files in zip
	if len(ordered) == 0 {
		for _, f := range zr.File {
			low := strings.ToLower(f.Name)
			if strings.HasSuffix(low, ".xhtml") || strings.HasSuffix(low, ".html") || strings.HasSuffix(low, ".htm") {
				ordered = append(ordered, f.Name)
			}
		}
	}

	var out strings.Builder
	for _, p := range ordered {
		raw, ok := readZip(p)
		if !ok {
			continue
		}
		s := string(raw)
		// Preserve paragraph breaks
		s = strings.ReplaceAll(s, "</p>", "\n")
		s = strings.ReplaceAll(s, "</div>", "\n")
		s = strings.ReplaceAll(s, "<br/>", "\n")
		s = strings.ReplaceAll(s, "<br>", "\n")
		s = strings.ReplaceAll(s, "<br />", "\n")
		s = strings.ReplaceAll(s, "</h1>", "\n\n")
		s = strings.ReplaceAll(s, "</h2>", "\n\n")
		s = strings.ReplaceAll(s, "</h3>", "\n\n")
		s = reHTMLTag.ReplaceAllString(s, "")
		s = html.UnescapeString(s)
		s = reSpaces.ReplaceAllString(s, " ")
		lines := strings.Split(s, "\n")
		for _, l := range lines {
			l = strings.TrimSpace(l)
			if l != "" {
				out.WriteString(l)
				out.WriteByte('\n')
			}
		}
		out.WriteByte('\n')
	}
	res := strings.TrimSpace(reMultiNL.ReplaceAllString(out.String(), "\n\n"))
	if res == "" {
		return "（此 EPUB 未解析出可读文本）", nil
	}
	return res, nil
}

// WrapBookPages splits full book text into lines & pages measured with the actual Noto CJK font.
func WrapBookPages(fb *FB, text string, fontSize, maxW, linesPerPage int) [][]string {
	var allLines []string
	paragraphs := strings.Split(text, "\n")
	for _, para := range paragraphs {
		if strings.TrimSpace(para) == "" {
			allLines = append(allLines, "")
			continue
		}
		var cur strings.Builder
		curW := 0
		for _, r := range para {
			rw := fb.MeasureText(string(r), fontSize)
			if curW+rw > maxW && cur.Len() > 0 {
				allLines = append(allLines, cur.String())
				cur.Reset()
				curW = 0
			}
			cur.WriteRune(r)
			curW += rw
		}
		if cur.Len() > 0 {
			allLines = append(allLines, cur.String())
		}
	}
	if len(allLines) == 0 {
		return [][]string{{"（空文件）"}}
	}
	var pages [][]string
	for i := 0; i < len(allLines); i += linesPerPage {
		end := i + linesPerPage
		if end > len(allLines) {
			end = len(allLines)
		}
		pages = append(pages, allLines[i:end])
	}
	return pages
}

func FindBookChapters(pages [][]string) []BookChapter {
	var chs []BookChapter
	for pi, page := range pages {
		for _, line := range page {
			t := strings.TrimSpace(line)
			if len([]rune(t)) > 0 && len([]rune(t)) <= 40 && reChapter.MatchString(t) {
				chs = append(chs, BookChapter{Title: t, Page: pi})
				break
			}
		}
	}
	return chs
}
