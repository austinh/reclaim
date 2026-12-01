package main

/*
#include <sys/attr.h>
#include <sys/vnode.h>
#include <unistd.h>
#include <string.h>
#include <errno.h>
#include <stdint.h>
#include <stdlib.h>

typedef struct {
	uint32_t objtype;
	int32_t dev;
	uint32_t nlink;
	uint32_t refcnt;
	uint64_t ino;
	int64_t alloc;
	int64_t priv;
	int64_t mtime;
	uint64_t cloneid;
	uint64_t extflags;
	uint32_t nameoff;
	uint32_t namelen;
	uint32_t valid;
} rent;

#define V_PRIV 1
#define V_CLONEID 2
#define V_REFCNT 4
#define V_EXTFLAGS 8

static void rattrs(struct attrlist *al, int full) {
	memset(al, 0, sizeof(*al));
	al->bitmapcount = ATTR_BIT_MAP_COUNT;
	al->commonattr = ATTR_CMN_RETURNED_ATTRS | ATTR_CMN_NAME | ATTR_CMN_DEVID | ATTR_CMN_OBJTYPE | ATTR_CMN_MODTIME | ATTR_CMN_FILEID;
	al->dirattr = ATTR_DIR_ALLOCSIZE;
	al->fileattr = ATTR_FILE_LINKCOUNT | ATTR_FILE_ALLOCSIZE;
	al->forkattr = ATTR_CMNEXT_EXT_FLAGS;
	if (full) al->forkattr |= ATTR_CMNEXT_PRIVATESIZE | ATTR_CMNEXT_CLONEID | ATTR_CMNEXT_CLONE_REFCNT;
}

// Each attribute is present only if its bit is in the returned set, in bit order:
// length, returned set, common, dir, file, then extended-common in the fork slot.
#define TAKE(cond, dst, n) do { if (cond) { memcpy((dst), p, (n)); p += (n); } } while (0)
static char *parse(char *p, rent *e, char *names, uint32_t *nused, uint32_t namecap) {
	char *start = p;
	uint32_t len;
	memcpy(&len, p, 4); p += 4;
	attribute_set_t ret;
	memcpy(&ret, p, sizeof ret); p += sizeof ret;
	memset(e, 0, sizeof *e);
	char *nm = NULL;
	attrreference_t nr = {0, 0};
	if (ret.commonattr & ATTR_CMN_NAME) {
		memcpy(&nr, p, sizeof nr);
		nm = p + nr.attr_dataoffset;
		p += sizeof nr;
	}
	TAKE(ret.commonattr & ATTR_CMN_DEVID, &e->dev, 4);
	TAKE(ret.commonattr & ATTR_CMN_OBJTYPE, &e->objtype, 4);
	if (ret.commonattr & ATTR_CMN_MODTIME) {
		struct timespec ts;
		memcpy(&ts, p, sizeof ts);
		p += sizeof ts;
		e->mtime = ts.tv_sec;
	}
	TAKE(ret.commonattr & ATTR_CMN_FILEID, &e->ino, 8);
	int64_t dalloc = 0, falloc = 0;
	TAKE(ret.dirattr & ATTR_DIR_ALLOCSIZE, &dalloc, 8);
	TAKE(ret.fileattr & ATTR_FILE_LINKCOUNT, &e->nlink, 4);
	TAKE(ret.fileattr & ATTR_FILE_ALLOCSIZE, &falloc, 8);
	TAKE(ret.forkattr & ATTR_CMNEXT_PRIVATESIZE, &e->priv, 8);
	TAKE(ret.forkattr & ATTR_CMNEXT_CLONEID, &e->cloneid, 8);
	TAKE(ret.forkattr & ATTR_CMNEXT_EXT_FLAGS, &e->extflags, 8);
	TAKE(ret.forkattr & ATTR_CMNEXT_CLONE_REFCNT, &e->refcnt, 4);
	e->alloc = e->objtype == VDIR ? dalloc : falloc;
	if (ret.forkattr & ATTR_CMNEXT_PRIVATESIZE) e->valid |= V_PRIV;
	if (ret.forkattr & ATTR_CMNEXT_CLONEID) e->valid |= V_CLONEID;
	if (ret.forkattr & ATTR_CMNEXT_CLONE_REFCNT) e->valid |= V_REFCNT;
	if (ret.forkattr & ATTR_CMNEXT_EXT_FLAGS) e->valid |= V_EXTFLAGS;
	uint32_t nl = nr.attr_length > 0 ? nr.attr_length - 1 : 0;
	if (nm && *nused + nl <= namecap) {
		memcpy(names + *nused, nm, nl);
		e->nameoff = *nused;
		e->namelen = nl;
		*nused += nl;
	}
	return start + len;
}

static int rbulk(int fd, char *buf, int bufsz, rent *out, int maxn, char *names, uint32_t namecap, int full) {
	struct attrlist al;
	rattrs(&al, full);
	int n = getattrlistbulk(fd, &al, buf, bufsz, FSOPT_ATTR_CMN_EXTENDED);
	if (n < 0) return -errno;
	char *p = buf;
	uint32_t used = 0;
	for (int i = 0; i < n && i < maxn; i++) p = parse(p, &out[i], names, &used, namecap);
	return n < maxn ? n : maxn;
}

static int rone(const char *path, char *buf, int bufsz, rent *out, char *names, uint32_t namecap) {
	struct attrlist al;
	rattrs(&al, 1);
	if (getattrlist(path, &al, buf, bufsz, FSOPT_NOFOLLOW | FSOPT_ATTR_CMN_EXTENDED) < 0) return -errno;
	uint32_t used = 0;
	parse(buf, out, names, &used, namecap);
	return 1;
}

static int rat(int fd, const char *name, char *buf, int bufsz, rent *out, char *names, uint32_t namecap) {
	struct attrlist al;
	rattrs(&al, 1);
	if (getattrlistat(fd, name, &al, buf, bufsz, FSOPT_NOFOLLOW | FSOPT_ATTR_CMN_EXTENDED) < 0) return -errno;
	uint32_t used = 0;
	parse(buf, out, names, &used, namecap);
	return 1;
}
*/
import "C"

import (
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

// ageEdges are the upper bounds, in days since last write, of acc.ages buckets.
var ageEdges = [...]int64{7, 30, 90, 365}

type acc struct {
	newest  atomic.Int64
	ages    [len(ageEdges) + 1]atomic.Int64
	bytes   atomic.Int64
	uniq    atomic.Int64
	files   atomic.Int64
	denied  atomic.Int64
	trapped atomic.Int64
}

const (
	kindInode uint8 = iota
	kindClone
)

type inoKey struct {
	dev  int32
	kind uint8
	ino  uint64
}

type hit struct {
	item int32
	n    uint32
}

// linkRec tracks blocks shared by several names: a multiply-linked inode, or the data
// stream of a full-clone family. It frees only when a selection holds all nlink holders.
type linkRec struct {
	size  int64
	nlink uint32
	nh    uint8
	hits  [3]hit
	more  []hit
}

const nShards = 128

type shard struct {
	sync.Mutex
	m map[inoKey]linkRec
}

type tracker struct {
	s       [nShards]shard
	dropped sync.Map
}

// drop makes buckets ignore an item whose files a later, enclosing item also walked.
func (t *tracker) drop(id int) { t.dropped.Store(int32(id), true) }

func newTracker() *tracker {
	t := &tracker{}
	for i := range t.s {
		t.s[i].m = make(map[inoKey]linkRec)
	}
	return t
}

func (t *tracker) add(k inoKey, nlink uint32, size int64, item int32) bool {
	sh := &t.s[k.ino%nShards]
	sh.Lock()
	defer sh.Unlock()
	r, ok := sh.m[k]
	if !ok {
		r = linkRec{size: size, nlink: nlink}
	}
	for i := uint8(0); i < r.nh; i++ {
		if r.hits[i].item == item {
			r.hits[i].n++
			sh.m[k] = r
			return false
		}
	}
	for i := range r.more {
		if r.more[i].item == item {
			r.more[i].n++
			sh.m[k] = r
			return false
		}
	}
	if int(r.nh) < len(r.hits) {
		r.hits[r.nh] = hit{item, 1}
		r.nh++
	} else {
		r.more = append(r.more, hit{item, 1})
	}
	sh.m[k] = r
	return true
}

func (r *linkRec) all() []hit {
	return append(append([]hit(nil), r.hits[:r.nh]...), r.more...)
}

// bucket is bytes that free when every item in items is selected. Clone buckets are an
// upper bound: an edited copy outside the scan can still hold the shared extents, and APFS
// doesn't say which files share which blocks.
type bucket struct {
	items []int
	bytes int64
	clone bool
}

// buckets groups shared bytes by the exact set of items that together hold every holder.
// pinned is per-item bytes kept alive by holders outside every scanned item.
func (t *tracker) buckets() ([]bucket, map[int]int64) {
	agg := map[string]*bucket{}
	pinned := map[int]int64{}
	for i := range t.s {
		for k, r := range t.s[i].m {
			hs := r.all()
			live := hs[:0]
			for _, h := range hs {
				if _, gone := t.dropped.Load(h.item); !gone {
					live = append(live, h)
				}
			}
			if hs = live; len(hs) == 0 {
				continue
			}
			var seen uint32
			for _, h := range hs {
				seen += h.n
			}
			if seen < r.nlink {
				for _, h := range hs {
					pinned[int(h.item)] += r.size
				}
				continue
			}
			ids := make([]int, len(hs))
			for j, h := range hs {
				ids[j] = int(h.item)
			}
			sort.Ints(ids)
			key := fmt.Sprint(k.kind, ids)
			b := agg[key]
			if b == nil {
				b = &bucket{items: ids, clone: k.kind == kindClone}
				agg[key] = b
			}
			b.bytes += r.size
		}
		t.s[i].m = nil
	}
	out := make([]bucket, 0, len(agg))
	for _, b := range agg {
		out = append(out, *b)
	}
	return out, pinned
}

// sharedTotal is the size of every shared block group seen, each counted once.
func (t *tracker) sharedTotal() (hardlinked, cloned int64) {
	for i := range t.s {
		t.s[i].Lock()
		for k, r := range t.s[i].m {
			if k.kind == kindClone {
				cloned += r.size
			} else {
				hardlinked += r.size
			}
		}
		t.s[i].Unlock()
	}
	return
}

type walker struct {
	full      bool
	sem       chan struct{}
	tr        *tracker
	files     atomic.Int64
	denied    atomic.Int64
	trapped   atomic.Int64
	unchecked atomic.Int64
	mu        sync.Mutex
	denies    []string
}

const maxDenySamples = 5000

func (w *walker) deny(path string, a *acc) {
	w.denied.Add(1)
	a.denied.Add(1)
	w.mu.Lock()
	if len(w.denies) < maxDenySamples {
		w.denies = append(w.denies, path)
	}
	w.mu.Unlock()
}

func newWalker() *walker {
	return &walker{sem: make(chan struct{}, 96), tr: newTracker()}
}

const (
	bulkBuf          = 128 << 10
	bulkMaxN         = 2048
	vDir             = 2
	efMayShareBlocks = 0x1
	refineMin        = 256 << 10
	vReg             = 1
)

type bulkMem struct {
	buf   []byte
	names []byte
	ents  []C.rent
}

var bulkPool = sync.Pool{New: func() any {
	return &bulkMem{buf: make([]byte, bulkBuf), names: make([]byte, bulkBuf), ents: make([]C.rent, bulkMaxN)}
}}

func (w *walker) size(id int, paths []string, a *acc) {
	var wg sync.WaitGroup
	m := bulkPool.Get().(*bulkMem)
	defer bulkPool.Put(m)
	for _, p := range paths {
		cs := C.CString(p)
		rc := C.rone(cs, (*C.char)(unsafe.Pointer(&m.buf[0])), bulkBuf, &m.ents[0], (*C.char)(unsafe.Pointer(&m.names[0])), bulkBuf)
		C.free(unsafe.Pointer(cs))
		if rc < 0 {
			continue
		}
		e := &m.ents[0]
		w.account(e, int32(id), a)
		if e.objtype == vDir {
			wg.Add(1)
			w.dir(p, int32(e.dev), int32(id), a, &wg)
		}
	}
	wg.Wait()
}

var nowUnix = time.Now().Unix()

// noteWrite folds a file's mtime into the item's newest-write time and its bytes-by-age
// histogram. Directories are skipped: their mtime moves whenever a child is added.
func (a *acc) noteWrite(mtime, bytes int64) {
	for {
		cur := a.newest.Load()
		if mtime <= cur || a.newest.CompareAndSwap(cur, mtime) {
			break
		}
	}
	days := (nowUnix - mtime) / 86400
	b := len(ageEdges)
	for i, e := range ageEdges {
		if days <= e {
			b = i
			break
		}
	}
	a.ages[b].Add(bytes)
}

func (w *walker) account(e *C.rent, id int32, a *acc) {
	alloc := int64(e.alloc)
	a.files.Add(1)
	w.files.Add(1)
	if e.objtype != vDir && e.nlink > 1 {
		if w.tr.add(inoKey{int32(e.dev), kindInode, uint64(e.ino)}, uint32(e.nlink), alloc, id) {
			a.bytes.Add(alloc)
			a.noteWrite(int64(e.mtime), alloc)
		}
		return
	}
	if e.objtype != vDir {
		a.noteWrite(int64(e.mtime), alloc)
	}
	a.bytes.Add(alloc)
	priv := alloc
	if e.valid&C.V_PRIV != 0 && int64(e.priv) < alloc {
		priv = int64(e.priv)
	}
	a.uniq.Add(priv)
	shared := alloc - priv
	if shared == 0 {
		return
	}
	if e.valid&C.V_CLONEID != 0 && e.valid&C.V_REFCNT != 0 && e.refcnt > 1 && e.cloneid != 0 {
		w.tr.add(inoKey{int32(e.dev), kindClone, uint64(e.cloneid)}, uint32(e.refcnt), shared, id)
		return
	}
	a.trapped.Add(shared)
	w.trapped.Add(shared)
}

// refine fetches private size and clone identity for one file. Asking for private size in
// the bulk read triples the walk, and EF_MAY_SHARE_BLOCKS misses old clones (Xcode,
// simulator assets report refcnt 0 and no flag), so we ask per file for anything flagged
// or big enough to matter and bound the rest via unchecked.
func (w *walker) refine(dirfd int, name string, e *C.rent) {
	var buf [512]byte
	var nm [256]byte
	var r C.rent
	cs := C.CString(name)
	defer C.free(unsafe.Pointer(cs))
	if C.rat(C.int(dirfd), cs, (*C.char)(unsafe.Pointer(&buf[0])), C.int(len(buf)), &r, (*C.char)(unsafe.Pointer(&nm[0])), C.uint32_t(len(nm))) == 1 {
		e.priv, e.cloneid, e.refcnt, e.valid = r.priv, r.cloneid, r.refcnt, r.valid
	}
}

func (w *walker) dir(path string, dev int32, id int32, a *acc, wg *sync.WaitGroup) {
	defer wg.Done()
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		w.deny(path, a)
		return
	}
	// A mount point lists with the covered directory's device, so check what was opened.
	var st unix.Stat_t
	if unix.Fstat(fd, &st) == nil && st.Dev != dev {
		unix.Close(fd)
		return
	}
	m := bulkPool.Get().(*bulkMem)
	var subs []string
	for {
		full := C.int(0)
		if w.full {
			full = 1
		}
		n := int(C.rbulk(C.int(fd), (*C.char)(unsafe.Pointer(&m.buf[0])), bulkBuf, &m.ents[0], bulkMaxN,
			(*C.char)(unsafe.Pointer(&m.names[0])), bulkBuf, full))
		if n <= 0 {
			if n < 0 {
				w.deny(path, a)
			}
			break
		}
		for i := 0; i < n; i++ {
			e := &m.ents[i]
			if e.objtype == vDir {
				if int32(e.dev) != dev || e.namelen == 0 {
					continue
				}
				subs = append(subs, path+"/"+string(m.names[e.nameoff:e.nameoff+e.namelen]))
			} else if !w.full && e.objtype == vReg && e.nlink <= 1 && e.namelen > 0 {
				if e.extflags&efMayShareBlocks != 0 || int64(e.alloc) >= refineMin {
					w.refine(fd, string(m.names[e.nameoff:e.nameoff+e.namelen]), e)
				} else {
					w.unchecked.Add(int64(e.alloc))
				}
			}
			w.account(e, id, a)
		}
	}
	bulkPool.Put(m)
	unix.Close(fd)
	for _, s := range subs {
		wg.Add(1)
		select {
		case w.sem <- struct{}{}:
			go func(s string) {
				defer func() { <-w.sem }()
				w.dir(s, dev, id, a, wg)
			}(s)
		default:
			w.dir(s, dev, id, a, wg)
		}
	}
}

// volumeHasSnapshots is true when blocks may be trapped by a snapshot, which
// EF_MAY_SHARE_BLOCKS doesn't flag, so every file needs its private size. mount must be a
// mount point: diskutil info fails on a plain directory like $HOME.
func volumeHasSnapshots(mount string) bool {
	info, err := plistJSON("diskutil", "info", "-plist", mount)
	if err != nil {
		return false
	}
	dev, _ := info["DeviceIdentifier"].(string)
	snaps, err := plistJSON("diskutil", "apfs", "listSnapshots", "-plist", dev)
	if err != nil {
		return false
	}
	ss, _ := snaps["Snapshots"].([]any)
	return len(ss) > 0
}
