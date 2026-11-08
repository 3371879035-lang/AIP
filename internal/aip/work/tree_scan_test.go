package work

import (
	"errors"
	"io"
	"io/fs"
	"testing"
	"testing/fstest"
)

func TestTreeScanReusesOneBufferWithoutSharingAcrossScans(t *testing.T) {
	data := make([]byte, 70001)
	data[0], data[len(data)-1] = 255, 128
	tree := &scanBufferFS{FS: fstest.MapFS{
		"large": {Data: data, Mode: 0600},
		"short": {Data: []byte("end"), Mode: 0600},
		"zero":  {Data: nil, Mode: 0600},
	}}
	want, err := stableTreeHashFS(tree.FS)
	if err != nil {
		t.Fatal(err)
	}
	var previous *byte
	for _, identities := range []map[string]fileIdentity{nil, {}} {
		tree.buffers = make(map[*byte]bool)
		digest, err := scanTree(tree, identities)
		if err != nil || digest != want || len(tree.buffers) != 1 || tree.writeTo != 0 {
			t.Fatalf("scan changed bytes or duplicated buffers: digest=%q err=%v buffers=%d WriteTo=%d", digest, err, len(tree.buffers), tree.writeTo)
		}
		for buffer := range tree.buffers {
			if buffer == previous {
				t.Fatal("independent scans share mutable scratch storage")
			}
			previous = buffer
		}
		if identities != nil && (identities["large"].hash != hashBytes(data) || identities["short"].hash != hashBytes([]byte("end")) || identities["zero"].hash != hashBytes(nil)) {
			t.Fatal("buffer reuse contaminated file hashes")
		}
	}
}

type scanBufferFS struct {
	fs.FS
	buffers map[*byte]bool
	writeTo int
}

func (s *scanBufferFS) Open(name string) (fs.File, error) {
	file, err := s.FS.Open(name)
	if err != nil {
		return nil, err
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, err
	}
	if info.IsDir() {
		return file, nil
	}
	return &scanBufferFile{File: file, owner: s}, nil
}

type scanBufferFile struct {
	fs.File
	owner *scanBufferFS
}

func (f *scanBufferFile) Read(p []byte) (int, error) {
	if len(p) > 0 {
		f.owner.buffers[&p[0]] = true
	}
	return f.File.Read(p)
}

func (f *scanBufferFile) WriteTo(w io.Writer) (int64, error) {
	f.owner.writeTo++
	return io.Copy(w, struct{ io.Reader }{f})
}

func TestTreeScanCollectsIdentitiesWithoutRereadingFiles(t *testing.T) {
	data := make([]byte, 1<<20)
	data[0], data[len(data)-1] = 255, 128
	tree := &snapshotReadFS{FS: fstest.MapFS{
		"data":  {Data: data, Mode: 0600},
		"empty": {Mode: fs.ModeDir | 0755},
	}}
	identities := make(map[string]fileIdentity)
	digest, err := scanTree(tree, identities)
	if err != nil {
		t.Fatal(err)
	}
	want, err := stableTreeHashFS(tree.FS)
	if err != nil || digest != want || identities["data"].hash != hashBytes(data) || identities["data"].mode.Perm() != 0600 || !identities["empty"].directory || len(identities) != 3 {
		t.Fatalf("lost tree or file identity: digest=%q want=%q identities=%+v err=%v", digest, want, identities, err)
	}
	t.Logf("read %d bytes to produce both tree and file identities", tree.bytes)
	if tree.bytes != int64(len(data)) {
		t.Fatalf("comparison reread data: %d bytes for %d bytes", tree.bytes, len(data))
	}
}

func TestTreeScanFailsClosedOnReadOrCloseError(t *testing.T) {
	for _, phase := range []string{"read", "close"} {
		t.Run(phase, func(t *testing.T) {
			failure := errors.New("injected " + phase + " error")
			tree := &failingTreeFS{MapFS: fstest.MapFS{"data": {Data: []byte("content"), Mode: 0600}}}
			if phase == "read" {
				tree.readErr = failure
			} else {
				tree.closeErr = failure
			}
			digest, err := scanTree(tree, make(map[string]fileIdentity))
			if digest != "" || !errors.Is(err, failure) || tree.closed != 1 {
				t.Fatalf("failed input accepted: digest=%q err=%v closes=%d", digest, err, tree.closed)
			}
		})
	}
}

func TestTreeScanDoesNotCollectUnsafeEntries(t *testing.T) {
	for _, mode := range []fs.FileMode{fs.ModeSymlink, fs.ModeNamedPipe, fs.ModeDevice} {
		identities := make(map[string]fileIdentity)
		digest, err := scanTree(fstest.MapFS{"unsafe": {Mode: mode | 0600}}, identities)
		_, collected := identities["unsafe"]
		if err == nil || digest != "" || collected {
			t.Fatalf("unsafe entry accepted: mode=%v digest=%q identities=%+v err=%v", mode, digest, identities, err)
		}
	}
}
