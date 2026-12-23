//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// 原有内存仓库忽略上下文，这里模拟真实数据库拒绝已取消的读写。
type backupContextSettingRepo struct {
	*mockSettingRepo
	onTerminalWrite func(context.Context) error
}

func (r *backupContextSettingRepo) GetValue(ctx context.Context, key string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return r.mockSettingRepo.GetValue(ctx, key)
}

func (r *backupContextSettingRepo) Set(ctx context.Context, key, value string) error {
	if err := r.checkWrite(ctx, key, value); err != nil {
		return err
	}
	return r.mockSettingRepo.Set(ctx, key, value)
}

func (r *backupContextSettingRepo) SetMultiple(ctx context.Context, values map[string]string) error {
	for key, value := range values {
		if err := r.checkWrite(ctx, key, value); err != nil {
			return err
		}
	}
	return r.mockSettingRepo.SetMultiple(ctx, values)
}

func (r *backupContextSettingRepo) checkWrite(ctx context.Context, key, value string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if key == settingKeyBackupRecords && r.onTerminalWrite != nil {
		var records []BackupRecord
		if err := json.Unmarshal([]byte(value), &records); err != nil {
			return err
		}
		if len(records) > 0 && records[len(records)-1].FinishedAt != "" {
			return r.onTerminalWrite(ctx)
		}
	}
	return nil
}

type backupContextDumper struct {
	*mockDumper
	onDump func(context.Context) error
}

func (d *backupContextDumper) Dump(ctx context.Context) (io.ReadCloser, error) {
	if err := d.onDump(ctx); err != nil {
		return nil, err
	}
	return d.mockDumper.Dump(ctx)
}

type backupContextUploadStore struct {
	*mockObjectStore
	afterUpload func(context.Context) error
}

func (s *backupContextUploadStore) UploadFile(ctx context.Context, key, filePath, contentType string) (int64, error) {
	size, err := s.mockObjectStore.UploadFile(ctx, key, filePath, contentType)
	if err != nil {
		return size, err
	}
	return size, s.afterUpload(ctx)
}

type backupDeadlineLockCache struct {
	fakeLeaderLockCache
	scheduledTTL time.Duration
	recordTTL    time.Duration
}

func (c *backupDeadlineLockCache) TryAcquireLeaderLock(ctx context.Context, key, owner string, ttl time.Duration) (bool, error) {
	switch key {
	case backupScheduledLeaderLockKey:
		c.scheduledTTL = ttl
	case "backup:records:writer":
		c.recordTTL = ttl
	}
	return c.fakeLeaderLockCache.TryAcquireLeaderLock(ctx, key, owner, ttl)
}

func TestBackupTimeout_BackgroundDeadline(t *testing.T) {
	for _, mode := range []string{"定时", "手动异步"} {
		t.Run(mode, func(t *testing.T) {
			repo := newMockSettingRepo()
			seedS3Config(t, repo)
			remaining := make(chan time.Duration, 1)
			dumper := &backupContextDumper{mockDumper: &mockDumper{}, onDump: func(ctx context.Context) error {
				deadline, ok := ctx.Deadline()
				if !ok {
					remaining <- 0
				} else {
					remaining <- time.Until(deadline)
				}
				return errors.New("测试导出中止")
			}}
			svc := newTestBackupService(repo, dumper, newMockObjectStore())
			t.Cleanup(svc.bgCancel)
			cache := &backupDeadlineLockCache{}
			svc.SetLeaderLock(cache, nil)
			if mode == "定时" {
				svc.runScheduledBackup()
			} else {
				_, err := svc.StartBackup(context.Background(), "manual", 14)
				require.NoError(t, err)
				svc.wg.Wait()
			}
			require.InDelta(t, float64(2*time.Hour), float64(<-remaining), float64(5*time.Second))
			if mode == "定时" {
				require.Greater(t, cache.scheduledTTL, 2*time.Hour+backupObjectCleanupTimeout+backupRecordSaveTimeout)
				require.Empty(t, cache.heldBy(backupScheduledLeaderLockKey), "最终状态保存后必须释放任务锁")
			}
			require.Equal(t, 35*time.Minute, cache.recordTTL, "记录写锁保持原有期限")
		})
	}
}

func TestBackupTimeout_TerminalStateSurvivesCancellation(t *testing.T) {
	for _, mode := range []string{"同步", "定时", "手动异步"} {
		for _, stage := range []string{"导出失败", "单对象上传失败", "分卷上传失败", "上传完成"} {
			t.Run(mode+"/"+stage, func(t *testing.T) {
				baseRepo := newMockSettingRepo()
				seedS3Config(t, baseRepo)
				store := newMockObjectStore()
				svc := newTestBackupService(baseRepo, &mockDumper{dumpData: entropyBackupFixture(384)}, store)
				t.Cleanup(svc.bgCancel)
				previous := archiveRecord("previous", "2026-12-17T00:00:00Z")
				previous.S3Key = "previous.sql.gz"
				store.objects[previous.S3Key] = []byte("必须保留的已有备份")
				require.NoError(t, svc.saveRecord(context.Background(), previous))
				terminalBudget := make(chan time.Duration, 1)
				svc.settingRepo = &backupContextSettingRepo{mockSettingRepo: baseRepo, onTerminalWrite: func(ctx context.Context) error {
					deadline, ok := ctx.Deadline()
					if !ok {
						terminalBudget <- 0
					} else {
						terminalBudget <- time.Until(deadline)
					}
					return nil
				}}
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				if mode != "同步" {
					cancel = svc.bgCancel
				}
				if stage == "导出失败" {
					svc.dumper = &backupContextDumper{mockDumper: &mockDumper{}, onDump: func(ctx context.Context) error {
						cancel()
						return ctx.Err()
					}}
				} else {
					if stage == "分卷上传失败" {
						svc.partSizeBytes = 64
					}
					uploadStore := &backupContextUploadStore{mockObjectStore: store, afterUpload: func(ctx context.Context) error {
						cancel()
						if stage == "上传完成" {
							return nil
						}
						return ctx.Err()
					}}
					svc.storeFactory = func(context.Context, *BackupS3Config) (BackupObjectStore, error) { return uploadStore, nil }
				}
				switch mode {
				case "同步":
					_, err := svc.CreateBackup(ctx, "manual", 14)
					if stage == "上传完成" {
						require.NoError(t, err)
					} else {
						require.ErrorIs(t, err, context.Canceled)
					}
				case "定时":
					svc.runScheduledBackup()
				case "手动异步":
					_, err := svc.StartBackup(ctx, "manual", 14)
					require.NoError(t, err)
					svc.wg.Wait()
				}
				records, err := svc.ListBackups(context.Background())
				require.NoError(t, err)
				require.Len(t, records, 2)
				for _, saved := range records {
					if saved.ID == previous.ID {
						require.Equal(t, "completed", saved.Status)
						continue
					}
					require.Empty(t, saved.Progress)
					require.NotEmpty(t, saved.FinishedAt)
					if stage == "上传完成" {
						require.Equal(t, "completed", saved.Status)
						require.Contains(t, store.objects, saved.S3Key)
					} else {
						require.Equal(t, "failed", saved.Status)
						require.Contains(t, saved.ErrorMsg, context.Canceled.Error())
					}
				}
				require.Contains(t, store.objects, previous.S3Key)
				if stage != "上传完成" {
					require.Len(t, store.objects, 1, "失败上传的对象必须清理，已有备份必须保留")
				}
				select {
				case budget := <-terminalBudget:
					require.Positive(t, budget)
					require.LessOrEqual(t, budget, time.Minute, "最终状态写入必须有独立且有限的期限")
				default:
					t.Fatal("没有持久化最终状态")
				}
				svc.opMu.Lock()
				backingUp := svc.backingUp
				svc.opMu.Unlock()
				require.False(t, backingUp)
			})
		}
	}
}

func TestBackupTimeout_CompletedArchiveCommitsAfterCancellation(t *testing.T) {
	repo := newMockSettingRepo()
	seedS3Config(t, repo)
	svc := newTestBackupService(repo, &mockDumper{}, newMockObjectStore())
	t.Cleanup(svc.bgCancel)
	svc.settingRepo = &backupContextSettingRepo{mockSettingRepo: repo}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store := &backupContextUploadStore{mockObjectStore: newMockObjectStore(), afterUpload: func(context.Context) error {
		cancel()
		return nil
	}}
	svc.storeFactory = func(context.Context, *BackupS3Config) (BackupObjectStore, error) { return store, nil }
	schedule := archiveSchedule(time.Now().Day())
	record, err := svc.createBackup(ctx, "scheduled", 14, schedule)
	require.NoError(t, err)
	saved, err := svc.GetBackupRecord(context.Background(), record.ID)
	require.NoError(t, err)
	require.Equal(t, "completed", saved.Status)
	require.NotNil(t, saved.MonthlyArchive)
	require.Empty(t, saved.ExpiresAt)
	checkpoint, err := repo.GetValue(context.Background(), settingKeyBackupArchiveCheckpoint)
	require.NoError(t, err)
	require.NotEmpty(t, checkpoint)
	require.Contains(t, saved.MonthlyArchive.Dates, checkpoint)
}

func TestBackupTimeout_DeadlineExceededPersistsFailure(t *testing.T) {
	for _, mode := range []string{"同步", "定时", "手动异步"} {
		t.Run(mode, func(t *testing.T) {
			repo := newMockSettingRepo()
			seedS3Config(t, repo)
			dumper := &backupContextDumper{onDump: func(ctx context.Context) error {
				<-ctx.Done()
				return ctx.Err()
			}}
			svc := newTestBackupService(repo, dumper, newMockObjectStore())
			t.Cleanup(svc.bgCancel)
			svc.settingRepo = &backupContextSettingRepo{mockSettingRepo: repo}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			svc.bgCtx = ctx
			switch mode {
			case "同步":
				_, err := svc.CreateBackup(ctx, "manual", 14)
				require.ErrorIs(t, err, context.DeadlineExceeded)
			case "定时":
				svc.runScheduledBackup()
			case "手动异步":
				_, err := svc.StartBackup(ctx, "manual", 14)
				require.NoError(t, err)
				svc.wg.Wait()
			}
			records, err := svc.ListBackups(context.Background())
			require.NoError(t, err)
			require.Len(t, records, 1)
			require.Equal(t, "failed", records[0].Status)
			require.Contains(t, records[0].ErrorMsg, context.DeadlineExceeded.Error())
			require.NotEmpty(t, records[0].FinishedAt)
			require.Empty(t, records[0].Progress)
		})
	}
}

func TestBackupTimeout_FinalStateWriteFailureIsReturned(t *testing.T) {
	for _, succeeded := range []bool{false, true} {
		t.Run(map[bool]string{false: "导出失败", true: "上传完成"}[succeeded], func(t *testing.T) {
			repo := newMockSettingRepo()
			seedS3Config(t, repo)
			writeErr := errors.New("测试最终状态写入失败")
			dumper := &mockDumper{dumpErr: io.ErrUnexpectedEOF}
			if succeeded {
				dumper.dumpErr = nil
			}
			store := newMockObjectStore()
			svc := newTestBackupService(repo, dumper, store)
			t.Cleanup(svc.bgCancel)
			svc.settingRepo = &backupContextSettingRepo{mockSettingRepo: repo, onTerminalWrite: func(context.Context) error { return writeErr }}
			record, err := svc.CreateBackup(context.Background(), "manual", 14)
			if succeeded {
				require.Equal(t, "completed", record.Status)
				require.Contains(t, store.objects, record.S3Key, "最终状态写入失败不能删除已上传的备份")
			} else {
				require.Equal(t, "failed", record.Status)
				require.ErrorIs(t, err, io.ErrUnexpectedEOF)
			}
			require.ErrorIs(t, err, writeErr)
		})
	}
}
