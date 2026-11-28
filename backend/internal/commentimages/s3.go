package commentimages

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"

	"trello.local/backend/internal/store"
)

const (
	MaxFileSize = 4 << 20
	MaxFiles    = 3
	BodyLimit   = MaxFiles*MaxFileSize + 256*1024
)

type Storage interface {
	Put(ctx context.Context, key, contentType string, data []byte) error
	Get(ctx context.Context, key string, size int) ([]byte, error)
	Delete(ctx context.Context, key string) error
}

type Bucket struct {
	client *s3.Client
	name   string
}

func Open(ctx context.Context, bucket, endpoint string) (*Bucket, error) {
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return nil, err
	}
	if cfg.Region == "" {
		return nil, errors.New("AWS_REGION is required when S3_BUCKET is set")
	}
	client := s3.NewFromConfig(cfg, func(opts *s3.Options) {
		if endpoint != "" {
			opts.BaseEndpoint = aws.String(endpoint)
			opts.UsePathStyle = true
		}
	})
	return &Bucket{client: client, name: bucket}, nil
}

func (b *Bucket) Put(ctx context.Context, key, contentType string, data []byte) error {
	_, err := b.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket: &b.name, Key: &key, ContentType: &contentType, Body: bytes.NewReader(data),
	})
	return err
}

func (b *Bucket) Get(ctx context.Context, key string, size int) ([]byte, error) {
	output, err := b.client.GetObject(ctx, &s3.GetObjectInput{Bucket: &b.name, Key: &key})
	if err != nil {
		return nil, err
	}
	defer output.Body.Close()
	return readImage(output.Body, size)
}

func readImage(src io.Reader, size int) ([]byte, error) {
	if size <= 0 || size > MaxFileSize {
		return nil, errors.New("invalid stored image size")
	}
	data, err := io.ReadAll(io.LimitReader(src, int64(size)+1))
	if err == nil && len(data) != size {
		err = errors.New("stored image size did not match metadata")
	}
	return data, err
}

func (b *Bucket) Delete(ctx context.Context, key string) error {
	_, err := b.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &b.name, Key: &key})
	return err
}

func Cleanup(ctx context.Context, db *gorm.DB, storage Storage) {
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		for range 10 {
			key, err := claimDeletion(ctx, db)
			if err != nil {
				if ctx.Err() == nil {
					log.Printf("claim comment image cleanup failed (%T)", err)
				}
				break
			}
			if key == "" {
				break
			}
			call, cancel := context.WithTimeout(ctx, 10*time.Second)
			err = storage.Delete(call, key)
			cancel()
			if err == nil {
				err = db.WithContext(ctx).Delete(&store.CommentImageGarbage{}, "object_key = ?", key).Error
			}
			if err != nil && ctx.Err() == nil {
				log.Printf("comment image cleanup will retry (%T)", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func claimDeletion(ctx context.Context, db *gorm.DB) (string, error) {
	var job store.CommentImageGarbage
	err := db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		err := tx.Where("available_at <= clock_timestamp()").Order("available_at").
			Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).Take(&job).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		return tx.Model(&job).UpdateColumn("available_at", gorm.Expr("clock_timestamp() + interval '1 minute'")).Error
	})
	return job.ObjectKey, err
}
