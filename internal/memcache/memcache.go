// Package memcache provides a lightweight in-memory read-through cache for
// public read APIs (article list, article detail, tag list), invalidated
// immediately on any write mutation.
package memcache

import (
	"JuneBlog/internal/message"
	"fmt"
	"sync"
)

var (
	mu            sync.RWMutex
	articleLists  = make(map[string]*message.ArticleListResp)
	articleDetail = make(map[int]*message.ArticleDetailResp)
	tagList       *message.TagListResp
	onInvalidate  []func()
)

// RegisterInvalidator registers a callback invoked whenever articles or tags change.
func RegisterInvalidator(fn func()) {
	mu.Lock()
	defer mu.Unlock()
	onInvalidate = append(onInvalidate, fn)
}

func listKey(page, pageSize int, tag int32) string {
	return fmt.Sprintf("%d:%d:%d", page, pageSize, tag)
}

func GetArticleList(page, pageSize int, tag int32) (*message.ArticleListResp, bool) {
	mu.RLock()
	defer mu.RUnlock()
	v, ok := articleLists[listKey(page, pageSize, tag)]
	return v, ok
}

func SetArticleList(page, pageSize int, tag int32, resp *message.ArticleListResp) {
	mu.Lock()
	defer mu.Unlock()
	articleLists[listKey(page, pageSize, tag)] = resp
}

func GetArticleDetail(id int) (*message.ArticleDetailResp, bool) {
	mu.RLock()
	defer mu.RUnlock()
	v, ok := articleDetail[id]
	return v, ok
}

func SetArticleDetail(id int, resp *message.ArticleDetailResp) {
	mu.Lock()
	defer mu.Unlock()
	articleDetail[id] = resp
}

func GetTagList() (*message.TagListResp, bool) {
	mu.RLock()
	defer mu.RUnlock()
	if tagList == nil {
		return nil, false
	}
	return tagList, true
}

func SetTagList(resp *message.TagListResp) {
	mu.Lock()
	defer mu.Unlock()
	tagList = resp
}

func InvalidateArticles() {
	mu.Lock()
	articleLists = make(map[string]*message.ArticleListResp)
	articleDetail = make(map[int]*message.ArticleDetailResp)
	cbs := append([]func(){}, onInvalidate...)
	mu.Unlock()
	for _, fn := range cbs {
		fn()
	}
}

func InvalidateTags() {
	mu.Lock()
	tagList = nil
	cbs := append([]func(){}, onInvalidate...)
	mu.Unlock()
	for _, fn := range cbs {
		fn()
	}
}
