package conns

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"
)

type fakeSource struct {
	conns  []Conn
	err    error
	closed []string
}

func (f *fakeSource) Connections(context.Context) ([]Conn, error) { return f.conns, f.err }

func (f *fakeSource) Close(_ context.Context, id string) error {
	f.closed = append(f.closed, id)
	return nil
}

var t0 = time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)

func TestList(t *testing.T) {
	sample := []Conn{{ID: "b", Start: t0.Add(time.Minute)}, {ID: "a", Start: t0}}
	tests := []struct {
		name      string
		conns     []Conn
		err       error
		available bool
		reason    string
		ids       []string
		wantErr   bool
	}{
		{"sorted by start", sample, nil, true, "", []string{"a", "b"}, false},
		{"none", nil, nil, true, "", []string{}, false},
		{"unsupported", nil, ErrUnsupported, false, ReasonUnsupported, []string{}, false},
		{"not running", nil, ErrNotRunning, false, ReasonNotRunning, []string{}, false},
		{"other error", nil, errors.New("boom"), false, "", nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := NewService(&fakeSource{conns: slices.Clone(tt.conns), err: tt.err})
			s.Now = func() time.Time { return t0 }
			r, err := s.List(context.Background())
			if tt.wantErr {
				if err == nil {
					t.Fatal("want error")
				}
				return
			}
			if err != nil || r.Available != tt.available || r.Reason != tt.reason || !r.Now.Equal(t0) {
				t.Fatalf("List = %+v, %v", r, err)
			}
			if r.Conns == nil {
				t.Fatal("Conns must not be nil (encodes as [])")
			}
			var ids []string
			for _, c := range r.Conns {
				ids = append(ids, c.ID)
			}
			if !slices.Equal(ids, tt.ids) && !(len(ids) == 0 && len(tt.ids) == 0) {
				t.Errorf("ids = %v, want %v", ids, tt.ids)
			}
		})
	}
}

func TestClose(t *testing.T) {
	src := &fakeSource{conns: []Conn{{ID: "a"}}}
	s := NewService(src)
	if err := s.Close(context.Background(), "gone"); !errors.Is(err, ErrNotFound) {
		t.Errorf("closing an unknown id = %v, want ErrNotFound", err)
	}
	if err := s.Close(context.Background(), "a"); err != nil || !slices.Equal(src.closed, []string{"a"}) {
		t.Errorf("Close = %v, closed %v", err, src.closed)
	}
	src.err = ErrNotRunning
	if err := s.Close(context.Background(), "a"); !errors.Is(err, ErrNotRunning) {
		t.Errorf("core not running = %v", err)
	}
}

func TestCloseUser(t *testing.T) {
	tests := []struct {
		name   string
		user   int64
		closed []string
	}{
		{"only that user's", 1, []string{"a", "c"}},
		{"user with none", 9, nil},
		// 0 是认不出的那些，不是一个用户。
		{"unknown is not a user", 0, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			src := &fakeSource{conns: []Conn{{ID: "a", UserID: 1}, {ID: "b", UserID: 2}, {ID: "c", UserID: 1}, {ID: "d"}}}
			n, err := NewService(src).CloseUser(context.Background(), tt.user)
			if err != nil || n != len(tt.closed) || !slices.Equal(src.closed, tt.closed) {
				t.Errorf("CloseUser = %d, %v; closed %v, want %v", n, err, src.closed, tt.closed)
			}
		})
	}
}
