// Package ssr serves pre-rendered initial HTML + inlined critical CSS + inlined
// initial JSON data for the home page and article detail pages, eliminating
// client-side API round trips and CSS render-blocking on cold first loads.
//
// It reads the live index.html and its hashed entry CSS directly from the
// frontend www directory and auto-reloads whenever index.html's mtime changes,
// keeping 100% compatibility with independent frontend CI/CD deployments.
package ssr

import (
	"JuneBlog/internal/config"
	"JuneBlog/internal/logic"
	"JuneBlog/internal/memcache"
	"JuneBlog/internal/message"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	defaultWWWDir   = "/data/juneblog/frontend/www"
	defaultPageSize = 15
)

var (
	reEntryCSS   = regexp.MustCompile(`<link\s+rel="stylesheet"[^>]*href="(/assets/index-[^"]+\.css)"[^>]*>`)
	reAppScope   = regexp.MustCompile(`\.common-layout\[(data-v-[a-zA-Z0-9]+)\]`)
	reMenuScope  = regexp.MustCompile(`\.menu\[(data-v-[a-zA-Z0-9]+)\]`)
	reHomeScope  = regexp.MustCompile(`\.home-container\[(data-v-[a-zA-Z0-9]+)\]`)
	shanghaiLoc  = time.FixedZone("CST", 8*3600)
	templateLock sync.RWMutex
	tplCache     *templateState
	pageLock     sync.RWMutex
	pageCache    = make(map[string]*renderedPage)
)

type templateState struct {
	mtime     time.Time
	rawHTML   string
	inlineCSS string
	cssTag    string
	appScope  string
	menuScope string
	homeScope string
}

type renderedPage struct {
	tplMtime time.Time
	plain    []byte
	gz       []byte
}

func init() {
	memcache.RegisterInvalidator(InvalidateAll)
}

// InvalidateAll clears all cached SSR HTML pages.
func InvalidateAll() {
	pageLock.Lock()
	pageCache = make(map[string]*renderedPage)
	pageLock.Unlock()
}

func wwwDir() string {
	sitemapPath := config.G.GetStrWithDefault(config.CommonKeySitemapPath, filepath.Join(defaultWWWDir, "sitemap.xml"))
	dir := filepath.Dir(sitemapPath)
	if dir == "" || dir == "." {
		return defaultWWWDir
	}
	return dir
}

func loadTemplate() (*templateState, error) {
	dir := wwwDir()
	indexPath := filepath.Join(dir, "index.html")
	st, err := os.Stat(indexPath)
	if err != nil {
		return nil, err
	}

	templateLock.RLock()
	if tplCache != nil && tplCache.mtime.Equal(st.ModTime()) {
		t := tplCache
		templateLock.RUnlock()
		return t, nil
	}
	templateLock.RUnlock()

	rawBytes, err := os.ReadFile(indexPath)
	if err != nil {
		return nil, err
	}
	rawHTML := string(rawBytes)
	ts := &templateState{
		mtime:   st.ModTime(),
		rawHTML: rawHTML,
	}

	if m := reEntryCSS.FindStringSubmatch(rawHTML); len(m) == 2 {
		ts.cssTag = m[0]
		cssFile := filepath.Join(dir, strings.TrimPrefix(m[1], "/"))
		if cssBytes, err := os.ReadFile(cssFile); err == nil {
			ts.inlineCSS = string(cssBytes)
			if sm := reAppScope.FindStringSubmatch(ts.inlineCSS); len(sm) == 2 {
				ts.appScope = sm[1]
			}
			if sm := reMenuScope.FindStringSubmatch(ts.inlineCSS); len(sm) == 2 {
				ts.menuScope = sm[1]
			}
			if sm := reHomeScope.FindStringSubmatch(ts.inlineCSS); len(sm) == 2 {
				ts.homeScope = sm[1]
			}
		}
	}

	templateLock.Lock()
	tplCache = ts
	templateLock.Unlock()
	InvalidateAll()
	return ts, nil
}

func gzipBytes(b []byte) []byte {
	var buf bytes.Buffer
	w, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil
	}
	_, _ = w.Write(b)
	_ = w.Close()
	return buf.Bytes()
}

// safeInlineJSON marshals v to JSON safe for embedding inside a <script> tag.
func safeInlineJSON(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	s := string(raw)
	s = strings.ReplaceAll(s, "</", `<\/`)
	s = strings.ReplaceAll(s, "<!--", `<\!--`)
	s = strings.ReplaceAll(s, "\u2028", `\u2028`)
	s = strings.ReplaceAll(s, "\u2029", `\u2029`)
	return s, nil
}

func scopeAttr(s string) string {
	if s == "" {
		return ""
	}
	return " " + s
}

func formatTS(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).In(shanghaiLoc).Format("2006/01/02 15:04:05")
}

func buildHomeDOM(tpl *templateState, list *message.ArticleListResp, tags *message.TagListResp) string {
	tagMap := make(map[int64]string, len(tags.Tags))
	for _, t := range tags.Tags {
		tagMap[int64(t.Id)] = t.Name
	}
	a := scopeAttr(tpl.appScope)
	m := scopeAttr(tpl.menuScope)
	h := scopeAttr(tpl.homeScope)

	var b strings.Builder
	b.Grow(8192)
	fmt.Fprintf(&b, `<div class="common-layout"%s><header class="header"%s>`, a, a)
	fmt.Fprintf(&b, `<nav class="menu" aria-label="主导航"%s><button type="button" class="menu-logo-btn" aria-label="JuneBlog 首页"%s><svg class="menu-logo" viewBox="0 0 32 32" fill="currentColor" aria-hidden="true"%s><rect x="2" y="2" width="8.5" height="8.5" rx="0.6"%s></rect><rect x="11.75" y="11.75" width="8.5" height="8.5" rx="0.6"%s></rect><rect x="21.5" y="11.75" width="8.5" height="8.5" rx="0.6"%s></rect><rect x="2" y="21.5" width="8.5" height="8.5" rx="0.6"%s></rect><rect x="11.75" y="21.5" width="8.5" height="8.5" rx="0.6"%s></rect></svg></button><div class="menu-right"%s><a href="/tag" class="menu-link"%s>Tags</a><a href="/tools" class="menu-link"%s>Tools</a><a href="/about" class="menu-link"%s>About</a><button type="button" role="switch" class="theme-switch" aria-checked="false" aria-label="切换到深色模式"%s><span class="theme-switch-track"%s><span class="theme-switch-thumb"%s></span></span></button></div></nav>`,
		m, m, m, m, m, m, m, m, m, m, m, m, m, m, m)
	fmt.Fprintf(&b, `</header><main class="main"%s><main class="view"%s><div class="home-container"%s>`, a, a, h)

	for _, art := range list.Articles {
		fmt.Fprintf(&b, `<article class="article-item"%s><div class="article-info"%s><h2 class="title"%s>%s</h2><div class="tags"%s>`,
			h, h, h, html.EscapeString(art.Name), h)
		if len(art.TagIds) > 0 {
			for _, tid := range art.TagIds {
				if name, ok := tagMap[tid]; ok {
					fmt.Fprintf(&b, `<span class="tag-chip"%s>#%s</span>`, h, html.EscapeString(name))
				}
			}
		} else {
			fmt.Fprintf(&b, `<span class="tag-chip tag-chip-muted"%s>NoTag</span>`, h)
		}
		fmt.Fprintf(&b, `<span class="meta-dot" aria-hidden="true"%s>·</span><span class="up-date"%s>%s</span></div>`,
			h, h, formatTS(art.CreateTs))
		fmt.Fprintf(&b, `<div class="abstract"%s><p class="abstract-text"%s>%s</p></div></div></article>`,
			h, h, html.EscapeString(art.Abstract))
	}

	b.WriteString(`</div></main></main></div>`)
	return b.String()
}

func injectHead(rawHTML, cssTag, inlineCSS, initialScript string) string {
	out := rawHTML
	if cssTag != "" && inlineCSS != "" {
		out = strings.Replace(out, cssTag, "<style>"+inlineCSS+"</style>", 1)
	}
	const darkInit = `<script>try{if(localStorage.getItem('vueuse-color-scheme')==='dark')document.documentElement.classList.add('dark')}catch(e){}</script>`
	inject := darkInit + "\n  " + initialScript
	if idx := strings.Index(out, "<script>"); idx != -1 {
		out = out[:idx] + inject + "\n  " + out[idx:]
	} else {
		out = strings.Replace(out, "</head>", "  "+inject+"\n</head>", 1)
	}
	return out
}

func writeRendered(c *gin.Context, rp *renderedPage) {
	c.Header("Content-Type", "text/html; charset=utf-8")
	c.Header("Cache-Control", "no-cache")
	c.Header("Vary", "Accept-Encoding")
	if len(rp.gz) > 0 && strings.Contains(c.GetHeader("Accept-Encoding"), "gzip") {
		c.Header("Content-Encoding", "gzip")
		c.Data(http.StatusOK, "text/html; charset=utf-8", rp.gz)
		return
	}
	c.Data(http.StatusOK, "text/html; charset=utf-8", rp.plain)
}

// HomeHandler serves pre-rendered HTML + inlined CSS + inlined initial data for `/`.
func HomeHandler(c *gin.Context) {
	tpl, err := loadTemplate()
	if err != nil {
		c.Status(http.StatusServiceUnavailable)
		return
	}

	const cacheKey = "home"
	pageLock.RLock()
	if rp, ok := pageCache[cacheKey]; ok && rp.tplMtime.Equal(tpl.mtime) {
		pageLock.RUnlock()
		writeRendered(c, rp)
		return
	}
	pageLock.RUnlock()

	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()

	listResp, err := logic.GetArticleListByParams(ctx, 1, defaultPageSize, 0)
	if err != nil {
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(tpl.rawHTML))
		return
	}
	tagResp, err := logic.TagListReq(ctx, message.None{})
	if err != nil {
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(tpl.rawHTML))
		return
	}

	initial := map[string]any{
		fmt.Sprintf("list:1:%d:", defaultPageSize): listResp,
		"tags": tagResp,
	}
	jsonStr, err := safeInlineJSON(initial)
	if err != nil {
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(tpl.rawHTML))
		return
	}

	initialScript := `<script>window.__JB_INITIAL__=` + jsonStr + `;</script>`
	htmlOut := injectHead(tpl.rawHTML, tpl.cssTag, tpl.inlineCSS, initialScript)
	dom := buildHomeDOM(tpl, listResp, tagResp)
	htmlOut = strings.Replace(htmlOut, `<div id="app"></div>`, `<div id="app">`+dom+`</div>`, 1)

	plain := []byte(htmlOut)
	rp := &renderedPage{
		tplMtime: tpl.mtime,
		plain:    plain,
		gz:       gzipBytes(plain),
	}
	pageLock.Lock()
	pageCache[cacheKey] = rp
	pageLock.Unlock()

	writeRendered(c, rp)
}

// DetailHandler serves HTML with inlined CSS and inlined article JSON for `/detail/:id`.
func DetailHandler(c *gin.Context) {
	tpl, err := loadTemplate()
	if err != nil {
		c.Status(http.StatusServiceUnavailable)
		return
	}

	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(tpl.rawHTML))
		return
	}

	cacheKey := fmt.Sprintf("detail:%d", id)
	pageLock.RLock()
	if rp, ok := pageCache[cacheKey]; ok && rp.tplMtime.Equal(tpl.mtime) {
		pageLock.RUnlock()
		writeRendered(c, rp)
		return
	}
	pageLock.RUnlock()

	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()

	detailResp, err := logic.ArticleDetailReq(ctx, id, message.None{})
	if err != nil || detailResp == nil {
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(tpl.rawHTML))
		return
	}

	initial := map[string]any{
		fmt.Sprintf("detail:%d", id): detailResp,
	}
	jsonStr, err := safeInlineJSON(initial)
	if err != nil {
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(tpl.rawHTML))
		return
	}

	initialScript := `<script>window.__JB_INITIAL__=` + jsonStr + `;</script>`
	htmlOut := injectHead(tpl.rawHTML, tpl.cssTag, tpl.inlineCSS, initialScript)

	plain := []byte(htmlOut)
	rp := &renderedPage{
		tplMtime: tpl.mtime,
		plain:    plain,
		gz:       gzipBytes(plain),
	}
	pageLock.Lock()
	pageCache[cacheKey] = rp
	pageLock.Unlock()

	writeRendered(c, rp)
}
