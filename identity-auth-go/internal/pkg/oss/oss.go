package oss

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"

	"identity-auth-go/internal/pkg/config"
	"identity-auth-go/internal/pkg/mask"

	alioss "github.com/aliyun/aliyun-oss-go-sdk/oss"
)

var (
	client *alioss.Client
	bucket *alioss.Bucket
)

// Init initializes the OSS client from config.
func Init() {
	cfg := config.GlobalConfig.OSS
	if cfg.Endpoint == "" {
		log.Printf("[oss] endpoint is empty, skipping OSS initialization")
		return
	}
	// Java's AliyunOssConfig forces Protocol.HTTPS. The Nacos endpoint is stored
	// without a scheme (e.g. oss-cn-shanghai.aliyuncs.com); default to HTTPS so
	// the Go SDK does not fall back to plain HTTP.
	endpoint := cfg.Endpoint
	if !strings.HasPrefix(endpoint, "http://") && !strings.HasPrefix(endpoint, "https://") {
		endpoint = "https://" + endpoint
	}
	var err error
	client, err = alioss.New(endpoint, cfg.AccessKeyId, cfg.AccessKeySecret)
	if err != nil {
		log.Printf("[oss] failed to create client: %v", err)
		return
	}
	bucket, err = client.Bucket(cfg.BucketName)
	if err != nil {
		log.Printf("[oss] failed to get bucket %s: %v", cfg.BucketName, err)
		return
	}
	log.Printf("[oss] initialized, endpoint=%s, bucket=%s", endpoint, cfg.BucketName)
}

// UploadFaceImg uploads a base64-encoded face image to OSS.
// match: true for matched faces, false for unmatched
// Returns the full URL of the uploaded image.
// Path rule: {match|no_match}/{idNo}/{name}.jpg
func UploadFaceImg(match bool, idNo, name string, base64Data string) (string, error) {
	if bucket == nil {
		return "", fmt.Errorf("OSS not initialized")
	}

	data, err := base64.StdEncoding.DecodeString(base64Data)
	if err != nil {
		return "", fmt.Errorf("invalid base64: %v", err)
	}

	path := getPath(match, idNo, name)
	log.Printf("[oss] uploading face image to path=%s", mask.MaskOSSPath(path))

	// Face photos are personal data: private, read back with the key (FaceImgBase64).
	err = bucket.PutObject(path, bytes.NewReader(data), alioss.ObjectACL(alioss.ACLPrivate))
	if err != nil {
		log.Printf("[oss] upload error: %v", err)
		return "", err
	}

	url := GetUrl(match, idNo, name)
	log.Printf("[oss] upload success, url=%s", mask.MaskURL(url))
	return url, nil
}

// GetUrl returns the URL recorded for a face image (not readable anonymously).
func GetUrl(match bool, idCardNum, name string) string {
	return config.GlobalConfig.OSS.UrlPrefix + "/" + getPath(match, idCardNum, name)
}

// FaceImgBase64 reads a stored face image with the OSS key and returns its
// base64 encoding; ("", false) if there is none or it cannot be read.
func FaceImgBase64(match bool, idCardNum, name string) (string, bool) {
	if bucket == nil {
		return "", false
	}
	path := getPath(match, idCardNum, name)
	body, err := bucket.GetObject(path)
	if err != nil {
		if se, ok := err.(alioss.ServiceError); !ok || se.StatusCode != http.StatusNotFound {
			log.Printf("[oss] failed to read %s: %v", mask.MaskOSSPath(path), err)
		}
		return "", false
	}
	defer body.Close()
	data, err := io.ReadAll(body)
	if err != nil {
		log.Printf("[oss] failed to read image body: %v", err)
		return "", false
	}
	return base64.StdEncoding.EncodeToString(data), true
}

func getPath(match bool, idNo, name string) string {
	prefix := "no_match"
	if match {
		prefix = "match"
	}
	return prefix + "/" + idNo + "/" + name + ".jpg"
}
