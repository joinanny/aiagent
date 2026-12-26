package web

import (
	"strings"
	"testing"
)

// The review list shows what still waits; what is finished is one choice away.
func TestReviewListHidesFinishedWorkUntilAllIsChosen(t *testing.T) {
	stub := `const st = {
	  reviews: ['open', 'approved', 'revise', 'superseded', 'approved', 'approved', 'approved'].map((status, i) => ({ id: 'r' + i, title: 'page' + i + ' ' + status, status })),
	  actions: ['approved', 'done', 'rejected'].map(status => ({ status }))
	}
	const tr = s => s, isUser = () => false, ago = () => '', sessOfReview = () => null, reviewTitleOf = id => id
	const h = (tag, attrs, ...kids) => kids.flat(9).filter(Boolean).join('|')
	const adminActionCard = a => 'request ' + a.status
	  const nightQueueCard = () => null
	`
	var got []string
	runChipJSWith(t, stub, []string{"shownRequests", "takerPicker", "reviewList"}, `console.log(JSON.stringify([reviewList(false), reviewList(true)]))`, &got)
	open, all := got[0], got[1]
	for _, want := range []string{"page0 open", "request approved"} {
		if !strings.Contains(open, want) || !strings.Contains(all, want) {
			t.Errorf("%q must be in both lists:\n%s\n%s", want, open, all)
		}
	}
	for _, past := range []string{"page1 approved", "page2 revise", "page3 superseded", "page6 approved", "request done", "request rejected", "ตรวจแล้วล่าสุด", "คำขอที่จบแล้ว"} {
		if strings.Contains(open, past) {
			t.Errorf("the default list still shows %q:\n%s", past, open)
		}
		if !strings.Contains(all, past) {
			t.Errorf("\"All\" does not show %q:\n%s", past, all)
		}
	}
}

func TestReviewFilterWordsAreTranslated(t *testing.T) {
	for _, f := range []string{"i18n.js", "i18n_ja.js", "i18n_ru.js", "i18n_zh.js"} {
		src := readWebFile(t, f)
		for _, key := range []string{"'คำขอที่จบแล้ว'", "'เฉพาะที่ค้างอยู่'", "'ทั้งหมด'", "'เลือกงานที่แสดง'"} {
			if !strings.Contains(src, key+":") {
				t.Errorf("%s has no translation for %s", f, key)
			}
		}
	}
}
