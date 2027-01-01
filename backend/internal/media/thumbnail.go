package media

import (
	"bytes"
	"container/list"
	"context"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"sync"
)

const (
	thumbnailMaxBytes   = 32 << 20
	thumbnailMaxEntries = 512
)

// A 16 MP source can take 128 MiB to decode. Limit in-flight image buffers
// independently of the number of thumbnails visible in a desktop session.
var thumbnailSlots = make(chan struct{}, 2)

type thumbnail struct {
	data []byte
	mime string
}

type thumbnailPair struct {
	key           string
	small, medium thumbnail
}

func (p thumbnailPair) cost() int { return cap(p.small.data) + cap(p.medium.data) }

type thumbnailJob struct {
	done    chan struct{}
	cancel  context.CancelFunc
	callers int
	images  thumbnailPair
	err     error
}

// One cache per storage profile/service. Keys contain the authenticated owner
// and immutable SHA-256. No signed URL or original bytes are cached.
type thumbnailCache struct {
	mu      sync.Mutex
	jobs    map[string]*thumbnailJob
	entries map[string]*list.Element
	lru     list.List
	used    int
}

func (c *thumbnailCache) add(p thumbnailPair) {
	if c.entries == nil {
		c.entries = make(map[string]*list.Element)
	}
	c.entries[p.key] = c.lru.PushFront(p)
	c.used += p.cost()
	for c.used > thumbnailMaxBytes || c.lru.Len() > thumbnailMaxEntries {
		old := c.lru.Remove(c.lru.Back()).(thumbnailPair)
		delete(c.entries, old.key)
		c.used -= old.cost()
	}
}

// Thumbnail authorizes every read, including warm hits. Both sizes share one
// verified download. An individual caller can leave without cancelling peers.
func (s *AssetService) Thumbnail(ctx context.Context, owner, assetID string, size int) ([]byte, string, error) {
	if size != 200 && size != 600 {
		return nil, "", ErrInvalidOriginal
	}
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	key, digest, err := s.originalKey(ctx, owner, assetID)
	if err != nil {
		return nil, "", err
	}
	c := &s.thumbnails
	var pair thumbnailPair
	c.mu.Lock()
	if e := c.entries[key]; e != nil {
		c.lru.MoveToFront(e)
		pair = e.Value.(thumbnailPair)
		c.mu.Unlock()
	} else {
		job := c.jobs[key]
		if job == nil {
			if c.jobs == nil {
				c.jobs = make(map[string]*thumbnailJob)
			}
			work, cancel := context.WithTimeout(context.WithoutCancel(ctx), s3RequestTimeout)
			job = &thumbnailJob{done: make(chan struct{}), cancel: cancel}
			c.jobs[key] = job
			go func() {
				defer cancel()
				job.images, job.err = s.makeThumbnails(work, key, digest)
				c.mu.Lock()
				if c.jobs[key] == job {
					delete(c.jobs, key)
					if job.err == nil {
						c.add(job.images)
					}
				}
				close(job.done)
				c.mu.Unlock()
			}()
		}
		job.callers++
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			c.mu.Lock()
			job.callers--
			if job.callers == 0 && c.jobs[key] == job {
				delete(c.jobs, key)
				job.cancel()
			}
			c.mu.Unlock()
			return nil, "", ctx.Err()
		case <-job.done:
			if job.err != nil {
				return nil, "", job.err
			}
			pair = job.images
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	thumb := pair.small
	if size == 600 {
		thumb = pair.medium
	}
	return bytes.Clone(thumb.data), thumb.mime, nil
}

func (s *AssetService) makeThumbnails(ctx context.Context, key, digest string) (thumbnailPair, error) {
	select {
	case thumbnailSlots <- struct{}{}:
		defer func() { <-thumbnailSlots }()
	case <-ctx.Done():
		return thumbnailPair{}, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return thumbnailPair{}, err
	}
	body, err := s.objects.Get(ctx, key)
	if err != nil {
		return thumbnailPair{}, ErrOriginalStorage
	}
	original, _, src, err := decodeOriginal(body)
	if body.Close() != nil {
		return thumbnailPair{}, ErrOriginalStorage
	}
	if err != nil || original.SHA256 != digest {
		return thumbnailPair{}, ErrOriginalMismatch
	}
	medium, err := encodeThumbnail(ctx, src, 600)
	if err != nil {
		return thumbnailPair{}, err
	}
	small := medium
	if max(original.Width, original.Height) > 200 {
		small, err = encodeThumbnail(ctx, src, 200)
		if err != nil {
			return thumbnailPair{}, err
		}
	}
	return thumbnailPair{key: key, small: small, medium: medium}, nil
}

func encodeThumbnail(ctx context.Context, src image.Image, edge int) (thumbnail, error) {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	long := max(sw, sh)
	edge = min(edge, long)
	w, h := max(1, (sw*edge+long/2)/long), max(1, (sh*edge+long/2)/long)
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	// Integrate source pixel coverage in premultiplied RGBA. Scaling one
	// scanline at a time avoids a full-size intermediate RGBA allocation.
	row := image.NewRGBA(image.Rect(0, 0, sw, 1))
	sums := make([]int64, 4*w)
	area := int64(sw * sh)
	for y := 0; y < h; y++ {
		if err := ctx.Err(); err != nil {
			return thumbnail{}, err
		}
		clear(sums)
		for sy := y * sh / h; sy*h < (y+1)*sh; sy++ {
			draw.Draw(row, row.Bounds(), src, b.Min.Add(image.Pt(0, sy)), draw.Src)
			dy := min((sy+1)*h, (y+1)*sh) - max(sy*h, y*sh)
			for x := 0; x < w; x++ {
				for sx := x * sw / w; sx*w < (x+1)*sw; sx++ {
					dx := min((sx+1)*w, (x+1)*sw) - max(sx*w, x*sw)
					weight := int64(dx * dy)
					for k := 0; k < 4; k++ {
						sums[x*4+k] += weight * int64(row.Pix[sx*4+k])
					}
				}
			}
		}
		for i, v := range sums {
			dst.Pix[y*dst.Stride+i] = byte((v + area/2) / area)
		}
	}
	var out bytes.Buffer
	mime := "image/jpeg"
	var err error
	if dst.Opaque() {
		err = jpeg.Encode(&out, dst, &jpeg.Options{Quality: 85})
	} else {
		mime = "image/png"
		err = png.Encode(&out, dst)
	}
	if err != nil {
		return thumbnail{}, err
	}
	return thumbnail{data: out.Bytes(), mime: mime}, nil
}
