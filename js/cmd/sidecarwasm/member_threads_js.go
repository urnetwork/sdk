//go:build js && wasm && sidecar_page && !ios_extension && !sidecar_http

// What the person left open, on ur.io's Bot (DESIGN-COMPUTE §36.11). The enrolled frame gets the number and the review's
// rows, each with the fields it shows. A run, a member, a file and an answer's choices stay at the key origin.
package main

import (
	"github.com/urnetwork/sidecar"
)

// One open or lately closed thread. Its words, repository and source are untrusted text.
type pageThreadRow struct {
	Id         string `json:"id"`
	Kind       string `json:"kind"`
	Title      string `json:"title"`
	Next       string `json:"next,omitempty"`
	Repository string `json:"repository,omitempty"`
	Branch     string `json:"branch,omitempty"`
	Source     string `json:"source,omitempty"`
	Closed     string `json:"closed,omitempty"`
	AgeMillis  int64  `json:"age_millis"`
	Amber      bool   `json:"amber,omitempty"`
}

// The page names every group but a repository's by its kind, in the person's language.
type pageThreadGroup struct {
	Kind string          `json:"kind"`
	Name string          `json:"name"`
	Rows []pageThreadRow `json:"rows"`
}

type pageThreadReview struct {
	Questions int               `json:"questions"`
	Work      int               `json:"work"`
	Problems  int               `json:"problems"`
	Amber     bool              `json:"amber"`
	Groups    []pageThreadGroup `json:"groups"`
}

// The review as the frame gets it. A review that can't be read is an error, never a zero.
func pageThreadsOf(review *sidecar.ThreadReview) (*pageThreadReview, error) {
	if review == nil {
		return nil, errPageView
	}
	view := &pageThreadReview{Questions: review.Questions, Work: review.Work, Problems: review.Problems, Amber: review.Amber,
		Groups: make([]pageThreadGroup, 0, len(review.Groups))}
	for _, group := range review.Groups {
		rows := make([]pageThreadRow, 0, len(group.Rows))
		for _, row := range group.Rows {
			if row == nil {
				return nil, errPageView
			}
			rows = append(rows, pageThreadRow{Id: row.Id, Kind: row.Kind, Title: row.Title, Next: row.Next, Repository: row.Repository,
				Branch: row.Branch, Source: row.Source, Closed: row.Closed, AgeMillis: row.AgeMillis, Amber: row.Amber})
		}
		view.Groups = append(view.Groups, pageThreadGroup{Kind: group.Kind, Name: group.Name, Rows: rows})
	}
	return view, nil
}
