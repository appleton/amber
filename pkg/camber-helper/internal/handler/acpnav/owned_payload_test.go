package acpnav

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

func TestOwnedPayloadLargeToolImageAndDelete(t *testing.T) {
	s := projectionServer(t)
	ctx := t.Context()
	for _, id := range []string{"one", "two"} {
		seedOwnedRow(t, s, id)
		require.NoError(t, s.EnrollOwned(ctx, id, nil))
		_, err := s.store.db.Exec(`INSERT INTO metadata(key,value) VALUES(?,?)`, "control/ownedRetry/"+id, "{}")
		require.NoError(t, err)
	}

	tool := projectionTestFrame("session", `{"sessionUpdate":"tool_call_update","toolCallId":"tool","rawOutput":"`+
		string(bytes.Repeat([]byte("x"), ownedPageBytes))+`","_meta":{"precise":9007199254740993}}`)
	image := json.RawMessage(`{"content":[{"type":"image","mimeType":"image/png","data":"` +
		base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{0x35}, ownedPageBytes)) + `"}],"messageId":"fixture"}`)
	for _, id := range []string{"one", "two"} {
		require.NoError(t, s.OwnedWrite(ctx, id, func(tx *OwnedTx) error {
			for kind, raw := range map[string]json.RawMessage{"acp": tool, "userMessage": image} {
				seq, err := tx.Append(kind, raw)
				require.NoError(t, err)
				require.NoError(t, tx.ExternalizeOwnedPayload(seq, raw))
			}
			return nil
		}))
	}
	assert.Equal(t, 2, storageCount(t, s.store, "SELECT count(*) FROM owned_blobs"))
	assert.Equal(t, 4, storageCount(t, s.store, "SELECT count(*) FROM owned_event_blobs"))

	for _, id := range []string{"one", "two"} {
		head, page, err := s.OwnedV2Page(ctx, id, 0, 128)
		require.NoError(t, err)
		require.EqualValues(t, 2, head)
		require.Len(t, page, 2)
		for i, ev := range page {
			_, batch, err := s.OwnedV2BatchPage(ctx, id, int64(i), 128)
			require.NoError(t, err)
			require.Equal(t, []methods.ConversationEvent{ev}, batch)
		}
		for _, ev := range page {
			ref, ok := parsePayloadReference(ev.Data)
			require.True(t, ok)
			var got bytes.Buffer
			for offset := int64(0); offset < ref.Size; {
				part, err := s.ReadOwnedPayload(ctx, "", methods.ConversationReadPayload{
					ConversationID: id, EventSeq: &ev.Seq, Offset: offset, Length: ownedInlineBytes - 7,
				})
				require.NoError(t, err)
				require.NotEmpty(t, part.Bytes)
				assert.Equal(t, ref.Size, part.Total)
				assert.Equal(t, ref.Digest, part.Digest)
				got.Write(part.Bytes)
				offset += int64(len(part.Bytes))
			}
			sum := sha256.Sum256(got.Bytes())
			assert.Equal(t, ref.Digest, hex.EncodeToString(sum[:]))
			var want []byte = tool
			if ev.Kind == "userMessage" {
				want = image
			}
			assert.True(t, bytes.Equal(want, got.Bytes()), "round trip of %s", ev.Kind)
			require.NoError(t, s.OwnedWrite(ctx, id, func(tx *OwnedTx) error {
				require.NoError(t, tx.HydrateOwnedEvent(&ev))
				assert.True(t, bytes.Equal(want, ev.Data))
				return nil
			}))
		}
	}

	_, err := s.ArchiveConversation(ctx, &methods.ACPNavArchiveConversationParams{ConversationID: "one"}, nil)
	require.NoError(t, err)
	_, archived, err := s.OwnedV2Page(ctx, "one", 0, 128)
	require.NoError(t, err)
	assert.Len(t, archived, 2)
	_, err = s.DeleteConversation(ctx, &methods.ACPNavDeleteConversationParams{ConversationID: "one"}, nil)
	require.NoError(t, err)
	assert.Equal(t, 2, storageCount(t, s.store, "SELECT count(*) FROM owned_blobs"))
	_, err = s.DeleteConversation(ctx, &methods.ACPNavDeleteConversationParams{ConversationID: "two"}, nil)
	require.NoError(t, err)
	for _, table := range []string{"conversation_events", "owned_event_blobs", "owned_blobs", "owned_blob_chunks"} {
		assert.Zero(t, storageCount(t, s.store, "SELECT count(*) FROM "+table), table)
	}
	assert.Zero(t, storageCount(t, s.store, `SELECT count(*) FROM metadata WHERE key LIKE 'control/ownedRetry/%'`))
	seq := int64(1)
	_, err = s.ReadOwnedPayload(ctx, "", methods.ConversationReadPayload{ConversationID: "two", EventSeq: &seq, Length: 1})
	require.ErrorIs(t, err, ErrOwnedNotFound)
}

func TestOwnedPayloadPageBudgetAndLegacyInline(t *testing.T) {
	s := projectionServer(t)
	ctx := t.Context()
	seedOwnedRow(t, s, "legacy")
	old := json.RawMessage(`{"text":"` + string(bytes.Repeat([]byte("é"), ownedPageBytes/2)) + `"}`)
	require.NoError(t, s.EnrollOwned(ctx, "legacy", func(tx *OwnedTx) error {
		for range 6 {
			if _, err := tx.Append("acp", string(bytes.Repeat([]byte("z"), ownedInlineBytes-300))); err != nil {
				return err
			}
		}
		_, err := tx.Append("acp", old)
		return err
	}))
	head, first, err := s.OwnedV2Page(ctx, "legacy", 0, 128)
	require.NoError(t, err)
	assert.EqualValues(t, 7, head)
	require.Len(t, first, 4)
	raw, err := json.Marshal(first)
	require.NoError(t, err)
	assert.LessOrEqual(t, len(raw), ownedPageBytes)
	_, second, err := s.OwnedV2Page(ctx, "legacy", first[len(first)-1].Seq, 128)
	require.NoError(t, err)
	last := second[len(second)-1]
	ref, ok := parsePayloadReference(last.Data)
	require.True(t, ok)
	assert.EqualValues(t, len(old), ref.Size)
	// Simulate the exact v2 layout, then reopen the schema through the migration.
	down, err := ownedMigrations.ReadFile("migrations_owned/003.down.sql")
	require.NoError(t, err)
	_, err = s.store.db.Exec(string(down))
	require.NoError(t, err)
	// SQLite permits both TEXT and BLOB storage in the v2 payload column.
	_, err = s.store.db.Exec("UPDATE conversation_events SET data_json=CAST(data_json AS TEXT) WHERE conversation_id=? AND seq=?", "legacy", last.Seq)
	require.NoError(t, err)
	require.NoError(t, s.EnableOwnedSchema(ctx))
	require.Equal(t, 1, storageCount(t, s.store, "SELECT count(*) FROM owned_inline_payloads WHERE size=?", len(old)))
	sum := sha256.Sum256(old)
	for offset := 0; offset < len(old); offset += ownedInlineBytes {
		part, err := s.ReadOwnedPayload(ctx, "", methods.ConversationReadPayload{ConversationID: "legacy", EventSeq: &last.Seq, Offset: int64(offset), Length: ownedInlineBytes})
		require.NoError(t, err)
		assert.Equal(t, hex.EncodeToString(sum[:]), part.Digest)
		assert.True(t, bytes.Equal(old[offset:min(offset+ownedInlineBytes, len(old))], part.Bytes))
	}
	rangeStart := int64(ownedInlineBytes - 3)
	part, err := s.ReadOwnedPayload(ctx, "", methods.ConversationReadPayload{ConversationID: "legacy", EventSeq: &last.Seq, Offset: rangeStart, Length: 12})
	require.NoError(t, err)
	assert.Equal(t, []byte(old[rangeStart:rangeStart+12]), part.Bytes)
	assert.Equal(t, hex.EncodeToString(sum[:]), part.Digest)
	_, rows, err := s.OwnedHeadPage(ctx, "legacy", 6, 128)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.True(t, bytes.Equal(old, rows[0].Data), "legacy row remains byte-identical")
}

func TestOwnedPayloadUploadRetryIsolationAndExpiry(t *testing.T) {
	s := projectionServer(t)
	ctx := t.Context()
	seedOwnedRow(t, s, "draft")
	data := bytes.Repeat([]byte("upload"), 200000)
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	id := methods.ConversationUploadIdentity{ConversationID: "draft", UploadID: uuid.NewString()}
	p := methods.ConversationBeginUpload{ConversationUploadIdentity: id, Size: int64(len(data)), Digest: digest}
	require.NoError(t, s.BeginOwnedUpload(ctx, "desktop", p))
	require.NoError(t, s.BeginOwnedUpload(ctx, "desktop", p))
	require.ErrorIs(t, s.BeginOwnedUpload(ctx, "other", p), ErrOwnedNotFound)
	p.Size++
	require.ErrorIs(t, s.BeginOwnedUpload(ctx, "desktop", p), ErrOwnedPayloadConflict)
	finish := methods.ConversationFinishUpload{ConversationUploadIdentity: id, Digest: digest}
	_, err := s.FinishOwnedUpload(ctx, "desktop", finish)
	require.ErrorIs(t, err, ErrOwnedPayloadConflict)
	for offset := 0; offset < len(data); offset += ownedInlineBytes - 100 {
		part := methods.ConversationWriteUpload{
			ConversationUploadIdentity: id, Offset: int64(offset), Bytes: data[offset:min(len(data), offset+ownedInlineBytes-100)],
		}
		require.ErrorIs(t, s.WriteOwnedUpload(ctx, "other", part), ErrOwnedNotFound)
		require.NoError(t, s.WriteOwnedUpload(ctx, "desktop", part))
		require.NoError(t, s.WriteOwnedUpload(ctx, "desktop", part))
		part.Bytes = []byte("wrong")
		require.ErrorIs(t, s.WriteOwnedUpload(ctx, "desktop", part), ErrOwnedPayloadConflict)
	}
	out, err := s.FinishOwnedUpload(ctx, "desktop", finish)
	require.NoError(t, err)
	require.Equal(t, id.UploadID, out.Handle)
	repeat, err := s.FinishOwnedUpload(ctx, "desktop", finish)
	require.NoError(t, err)
	assert.Equal(t, out, repeat)
	var clear []byte
	require.NoError(t, s.store.db.QueryRow(`SELECT data FROM owned_upload_chunks WHERE offset=0`).Scan(&clear))
	assert.False(t, bytes.Contains(clear, []byte("uploaduploadupload")))
	var content bytes.Buffer
	require.NoError(t, s.ReadOwnedUpload(ctx, "draft", "desktop", out.Handle, &content))
	assert.True(t, bytes.Equal(data, content.Bytes()))
	pull := methods.ConversationReadPayload{ConversationID: "draft", UploadHandle: &out.Handle, Offset: ownedInlineBytes - 102, Length: 14}
	sub, err := s.ReadOwnedPayload(ctx, "desktop", pull)
	require.NoError(t, err)
	assert.Equal(t, digest, sub.Digest)
	assert.Equal(t, data[pull.Offset:pull.Offset+14], sub.Bytes)
	_, err = s.ReadOwnedPayload(ctx, "other", pull)
	require.ErrorIs(t, err, ErrOwnedNotFound)
	require.NoError(t, s.ReleaseOwnedUploads(ctx, "desktop"))
	_, err = s.ReadOwnedPayload(ctx, "desktop", pull)
	require.NoError(t, err)
	unused := methods.ConversationBeginUpload{ConversationUploadIdentity: methods.ConversationUploadIdentity{
		ConversationID: "draft", UploadID: uuid.NewString(),
	}, Size: int64(len(data)), Digest: digest}
	require.NoError(t, s.BeginOwnedUpload(ctx, "desktop", unused))
	require.NoError(t, s.ReleaseOwnedUploads(ctx, "desktop"))
	assert.Equal(t, 1, storageCount(t, s.store, "SELECT count(*) FROM owned_uploads"))
	_, err = s.store.db.Exec(`UPDATE owned_uploads SET expires=?`, time.Now().Add(-time.Minute).Unix())
	require.NoError(t, err)
	require.NoError(t, s.ReleaseOwnedUploads(ctx, ""))
	assert.Zero(t, storageCount(t, s.store, "SELECT count(*) FROM owned_uploads"))
	assert.Zero(t, storageCount(t, s.store, "SELECT count(*) FROM owned_upload_chunks"))
}

func TestUploadReservationCount(t *testing.T) {
	s := projectionServer(t)
	seedOwnedRow(t, s, "draft")
	_, err := s.store.db.Exec(`WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<1024)
 INSERT INTO owned_uploads(conversation_id,upload_id,owner,size,digest,expires)
 SELECT 'draft',printf('%08x-0000-0000-0000-000000000000',i),'owner',1,zeroblob(32),4000000000 FROM n`)
	require.NoError(t, err)
	p := methods.ConversationBeginUpload{ConversationUploadIdentity: methods.ConversationUploadIdentity{ConversationID: "draft", UploadID: "00000001-0000-0000-0000-000000000000"}, Size: 1, Digest: hex.EncodeToString(make([]byte, 32))}
	require.NoError(t, s.BeginOwnedUpload(t.Context(), "owner", p))
	p.UploadID = uuid.NewString()
	require.ErrorIs(t, s.BeginOwnedUpload(t.Context(), "owner", p), ErrOwnedPayloadTooLarge)
}
func TestPayloadReferenceAfterExtensionField(t *testing.T) {
	raw := json.RawMessage(`{"version":1,"payloadRef":{"size":1,"digest":"` + hex.EncodeToString(make([]byte, 32)) + `"}}`)
	_, ok := parsePayloadReference(raw)
	require.True(t, ok)
}
