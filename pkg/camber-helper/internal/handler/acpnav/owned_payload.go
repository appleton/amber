package acpnav

import (
	"bytes"
	"context"
	"crypto/cipher"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/google/uuid"
	sqlite "github.com/mattn/go-sqlite3"

	"github.com/appleton/camber/pkg/camber-helper/methods"
)

const (
	ownedPageBytes       = 1 << 20
	ownedInlineBytes     = methods.ConversationPayloadChunkBytes
	ownedUploadLimit     = 256 << 20
	ownedUploadBudget    = 1 << 30
	ownedUploadTTL       = time.Hour
	ownedRecoveryReserve = 64 << 20
)

var (
	ErrOwnedStorageFull     = errors.New("owned storage has insufficient space")
	ErrOwnedPayloadTooLarge = errors.New("owned payload exceeds byte budget")
	ErrOwnedPayloadConflict = errors.New("owned payload size, offset or digest conflict")
	ErrOwnedCorruptPayload  = errors.New("owned payload is missing or corrupt")
)

const ownedUploadSchema = `
CREATE TABLE IF NOT EXISTS owned_uploads (
 conversation_id TEXT NOT NULL REFERENCES conversations ON DELETE CASCADE,
 upload_id TEXT NOT NULL, owner TEXT NOT NULL, size INTEGER NOT NULL,
 digest BLOB NOT NULL, expires INTEGER NOT NULL, written INTEGER NOT NULL DEFAULT 0,
 finished INTEGER NOT NULL DEFAULT 0, PRIMARY KEY(conversation_id,upload_id)
) WITHOUT ROWID;
CREATE INDEX IF NOT EXISTS owned_upload_expiry ON owned_uploads(expires);
CREATE TABLE IF NOT EXISTS owned_upload_chunks (
 conversation_id TEXT NOT NULL, upload_id TEXT NOT NULL, offset INTEGER NOT NULL, data BLOB NOT NULL,
 PRIMARY KEY(conversation_id,upload_id,offset),
 FOREIGN KEY(conversation_id,upload_id) REFERENCES owned_uploads ON DELETE CASCADE
) WITHOUT ROWID;
`

// OwnedStorageError preserves SQLite's full-disk diagnosis for the v2 adapter.
func OwnedStorageError(err error) error {
	var dbError sqlite.Error
	if errors.As(err, &dbError) && dbError.Code == sqlite.ErrFull {
		return errors.Join(ErrOwnedStorageFull, err)
	}
	return err
}

// ExternalizeOwnedPayload moves a large event's original JSON into chunk rows
// in the same transaction. Run after append hooks have inspected inline JSON.
func (t *OwnedTx) ExternalizeOwnedPayload(seq int64, raw json.RawMessage) error {
	if len(raw) <= ownedInlineBytes {
		return nil
	}
	if err := t.checkPayloadSpace(int64(len(raw))); err != nil {
		return err
	}
	sum := sha256.Sum256(raw)
	digest := sum[:]
	res, err := t.tx.ExecContext(t.ctx, `INSERT INTO owned_blobs(digest,size) VALUES(?,?) ON CONFLICT DO NOTHING`, digest, len(raw))
	if err != nil {
		return OwnedStorageError(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 0 {
		for ordinal, offset := 0, 0; offset < len(raw); ordinal, offset = ordinal+1, offset+ownedInlineBytes {
			if _, err := t.tx.ExecContext(t.ctx, `INSERT INTO owned_blob_chunks VALUES(?,?,?)`,
				digest, ordinal, []byte(raw[offset:min(len(raw), offset+ownedInlineBytes)])); err != nil {
				return OwnedStorageError(err)
			}
		}
	}
	if _, err := t.tx.ExecContext(t.ctx, `INSERT INTO owned_event_blobs VALUES(?,?,?)`, t.id, seq, digest); err != nil {
		return OwnedStorageError(err)
	}
	ref, err := payloadReference(digest, int64(len(raw)))
	if err != nil {
		return err
	}
	_, err = t.tx.ExecContext(t.ctx, `UPDATE conversation_events SET data_json=? WHERE conversation_id=? AND seq=?`, []byte(ref), t.id, seq)
	return OwnedStorageError(err)
}

// ExternalizeOwnedRange is the bounded promotion hook for rows inserted in
// bulk by import. It retains one large frame at a time.
func (t *OwnedTx) ExternalizeOwnedRange(first, last int64) error {
	for after := first - 1; after < last; {
		var seq int64
		var raw []byte
		err := t.tx.QueryRowContext(t.ctx, `SELECT seq,data_json FROM conversation_events
 WHERE conversation_id=? AND seq>? AND seq<=? AND octet_length(data_json)>? ORDER BY seq LIMIT 1`,
			t.id, after, last, ownedInlineBytes).Scan(&seq, &raw)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return err
		}
		if err := t.ExternalizeOwnedPayload(seq, raw); err != nil {
			return err
		}
		after = seq
	}
	return nil
}

// HydrateOwnedEvent reads an internal (CLI, adoption comparison) event at its
// original shape. The wire v2 path uses OwnedV2Page and ReadOwnedPayload.
func (t *OwnedTx) HydrateOwnedEvent(event *methods.ConversationEvent) error {
	ref, ok := parsePayloadReference(event.Data)
	if !ok {
		return nil
	}
	p := methods.ConversationReadPayload{ConversationID: t.id, EventSeq: &event.Seq}
	var out bytes.Buffer
	for p.Offset < ref.Size {
		p.Length = ownedInlineBytes
		chunk, err := t.readEventPayload(p)
		if err != nil {
			return err
		}
		if chunk.Digest != ref.Digest || chunk.Total != ref.Size || len(chunk.Bytes) == 0 {
			return ErrOwnedCorruptPayload
		}
		out.Write(chunk.Bytes)
		p.Offset += int64(len(chunk.Bytes))
	}
	sum := sha256.Sum256(out.Bytes())
	if hex.EncodeToString(sum[:]) != ref.Digest || !json.Valid(out.Bytes()) {
		return ErrOwnedCorruptPayload
	}
	event.Data = out.Bytes()
	return nil
}

// OwnedV2Page bounds both events and inline bytes in a single WAL snapshot.
// Legacy large inline rows can be read without modifying their original bytes.
func (s *Server) OwnedV2Page(ctx context.Context, id string, after int64, limit int) (int64, []methods.ConversationEvent, error) {
	if after < 0 || after > methods.ConversationMaxSeq || limit < 1 || limit > methods.ConversationPageSize {
		return 0, nil, ErrOwnedCursorAhead
	}
	return s.ownedHeadPage(ctx, id, after, limit, true, true)
}

// OwnedV2BatchPage also bounds the referenced data a batch consumer hydrates
// before applying its rows together. A single large reference can progress.
func (s *Server) OwnedV2BatchPage(ctx context.Context, id string, after int64, limit int) (int64, []methods.ConversationEvent, error) {
	head, rows, err := s.OwnedV2Page(ctx, id, after, limit)
	return head, boundedReferences(rows), err
}

func boundedReferences(rows []methods.ConversationEvent) []methods.ConversationEvent {
	var referenced int64
	for i, row := range rows {
		if ref, ok := parsePayloadReference(row.Data); ok {
			if referenced > 0 && ref.Size > ownedPageBytes-referenced {
				return rows[:i]
			}
			referenced += ref.Size
		}
	}
	return rows
}

func (t *OwnedTx) ownedHead() (int64, error) {
	var head int64
	err := t.tx.QueryRowContext(t.ctx, `SELECT coalesce(max(seq),0) FROM conversation_events WHERE conversation_id=?`, t.id).Scan(&head)
	return head, err
}

func (s *Server) ReadOwnedPayload(ctx context.Context, owner string, p methods.ConversationReadPayload) (methods.ConversationReadPayloadResult, error) {
	if (p.EventSeq == nil) == (p.UploadHandle == nil) || p.Offset < 0 || p.Length <= 0 || p.Length > ownedInlineBytes ||
		p.Offset > methods.ConversationMaxSeq-int64(p.Length) {
		return methods.ConversationReadPayloadResult{}, ErrOwnedPayloadConflict
	}
	tx, err := s.store.snapshots.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return methods.ConversationReadPayloadResult{}, err
	}
	defer tx.Rollback()
	t := OwnedTx{ctx: ctx, tx: tx, id: p.ConversationID}
	if p.EventSeq != nil {
		return t.readEventPayload(p)
	}
	return t.readUploadPayload(s.ownedUploadCipher, owner, *p.UploadHandle, p.Offset, p.Length)
}

func (t *OwnedTx) readEventPayload(p methods.ConversationReadPayload) (methods.ConversationReadPayloadResult, error) {
	var out methods.ConversationReadPayloadResult
	var digest []byte
	err := t.tx.QueryRowContext(t.ctx, `SELECT b.digest,b.size FROM owned_event_blobs e JOIN owned_blobs b ON b.digest=e.digest
 WHERE e.conversation_id=? AND e.seq=?`, t.id, *p.EventSeq).Scan(&digest, &out.Total)
	if errors.Is(err, sql.ErrNoRows) {
		digest, out.Total, err = t.inlineDigest(*p.EventSeq)
		if err != nil {
			return out, err
		}
		if p.Offset > out.Total {
			return out, ErrOwnedPayloadConflict
		}
		out.Bytes, err = t.inlineEventChunk(*p.EventSeq, p.Offset, p.Length)
	} else if err == nil {
		out.Bytes, err = t.blobRange(digest, out.Total, p.Offset, p.Length)
	}
	out.Digest = hex.EncodeToString(digest)
	return out, err
}

func (t *OwnedTx) blobRange(digest []byte, total, offset int64, length int) ([]byte, error) {
	if offset > total {
		return nil, ErrOwnedPayloadConflict
	}
	want := min(int64(length), total-offset)
	out := make([]byte, 0, want)
	for int64(len(out)) < want {
		pos := offset + int64(len(out))
		var raw []byte
		err := t.tx.QueryRowContext(t.ctx, `SELECT data FROM owned_blob_chunks WHERE digest=? AND ordinal=?`,
			digest, pos/ownedInlineBytes).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) || (err == nil && int64(len(raw)) != min(ownedInlineBytes, total-pos/ownedInlineBytes*ownedInlineBytes)) {
			return nil, ErrOwnedCorruptPayload
		}
		if err != nil {
			return nil, err
		}
		start := pos % ownedInlineBytes
		out = append(out, raw[start:min(int64(len(raw)), start+want-int64(len(out)))]...)
	}
	return out, nil
}

// Index existing immutable inline events once during the schema upgrade.
func indexLegacyPayloads(ctx context.Context, tx *sql.Tx, filter string, args ...any) error {
	rows, err := tx.QueryContext(ctx, "SELECT conversation_id,seq FROM conversation_events WHERE octet_length(data_json)>? "+filter, append([]any{ownedInlineBytes}, args...)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		t := OwnedTx{ctx: ctx, tx: tx}
		var seq int64
		if err := rows.Scan(&t.id, &seq); err != nil {
			return err
		}
		digest, size, err := t.hashInlineEvent(seq)
		if err != nil {
			return err
		}
		if err := t.putInlineDigest(seq, digest, size); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (t *OwnedTx) putInlineDigest(seq int64, digest []byte, size int64) error {
	_, err := t.tx.ExecContext(t.ctx, "INSERT INTO owned_inline_payloads VALUES(?,?,?,?)", t.id, seq, digest, size)
	return err
}

func (t *OwnedTx) inlineDigest(seq int64) ([]byte, int64, error) {
	var digest []byte
	var size int64
	err := t.tx.QueryRowContext(t.ctx, "SELECT digest,size FROM owned_inline_payloads WHERE conversation_id=? AND seq=?", t.id, seq).Scan(&digest, &size)
	if errors.Is(err, sql.ErrNoRows) {
		return t.hashInlineEvent(seq)
	}
	return digest, size, err
}

func (t *OwnedTx) hashInlineEvent(seq int64) ([]byte, int64, error) {
	var total int64
	err := t.tx.QueryRowContext(t.ctx, `SELECT octet_length(data_json) FROM conversation_events WHERE conversation_id=? AND seq=?`, t.id, seq).Scan(&total)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, ErrOwnedNotFound
	}
	if err != nil {
		return nil, 0, err
	}
	h := sha256.New()
	for offset := int64(0); offset < total; offset += ownedInlineBytes {
		raw, err := t.inlineEventChunk(seq, offset, ownedInlineBytes)
		if err != nil {
			return nil, 0, err
		}
		if offset == 0 && total <= ownedInlineBytes {
			if _, ok := parsePayloadReference(raw); ok {
				return nil, 0, ErrOwnedCorruptPayload
			}
		}
		h.Write(raw)
	}
	return h.Sum(nil), total, nil
}

func (t *OwnedTx) inlineEventChunk(seq, offset int64, length int) ([]byte, error) {
	var raw []byte
	err := t.tx.QueryRowContext(t.ctx, `SELECT substr(CAST(data_json AS BLOB),?,?) FROM conversation_events
 WHERE conversation_id=? AND seq=?`, offset+1, length, t.id, seq).Scan(&raw)
	return raw, err
}

func payloadReference(digest []byte, total int64) (json.RawMessage, error) {
	return json.Marshal(methods.ConversationExternalPayload{PayloadRef: methods.ConversationPayloadReference{
		Digest: hex.EncodeToString(digest), Size: total,
	}})
}

func parsePayloadReference(raw json.RawMessage) (methods.ConversationPayloadReference, bool) {
	if !bytes.HasPrefix(raw, []byte(`{"payloadRef":`)) {
		return methods.ConversationPayloadReference{}, false
	}
	var envelope methods.ConversationExternalPayload
	err := json.Unmarshal(raw, &envelope)
	return envelope.PayloadRef, err == nil && envelope.PayloadRef.Size > 0 && len(envelope.PayloadRef.Digest) == sha256.Size*2
}

// BeginOwnedUpload reserves space against the aggregate budget. The owner is
// an authenticated server-side scope, shared only by authorized retries.
func (s *Server) BeginOwnedUpload(ctx context.Context, owner string, p methods.ConversationBeginUpload) error {
	digest, err := decodeOwnedDigest(p.Digest)
	if err != nil || owner == "" || p.Size <= 0 || uuid.Validate(p.UploadID) != nil {
		return ErrOwnedPayloadConflict
	}
	if p.Size > ownedUploadLimit {
		return ErrOwnedPayloadTooLarge
	}
	return OwnedStorageError(s.withOwnedTx(ctx, p.ConversationID, func(t *OwnedTx) error {
		if err := t.checkUploadTarget(); err != nil {
			return err
		}
		now := time.Now()
		if _, err := t.tx.ExecContext(ctx, `DELETE FROM owned_uploads WHERE expires<=?`, now.Unix()); err != nil {
			return err
		}
		old, err := t.upload(owner, p.UploadID)
		switch {
		case err == nil:
			if old.total != p.Size || !bytes.Equal(old.digest, digest) {
				return ErrOwnedPayloadConflict
			}
			return nil
		case !errors.Is(err, ErrOwnedNotFound):
			return err
		}
		var reserved int64
		if err := t.tx.QueryRowContext(ctx, `SELECT coalesce(sum(size-written),0) FROM owned_uploads`).Scan(&reserved); err != nil {
			return err
		}
		var allocated int64
		if err := t.tx.QueryRowContext(ctx, `SELECT coalesce(sum(size),0) FROM owned_uploads`).Scan(&allocated); err != nil {
			return err
		}
		if allocated+p.Size > ownedUploadBudget {
			return ErrOwnedPayloadTooLarge
		}
		if err := t.checkPayloadSpace(reserved + p.Size); err != nil {
			return err
		}
		err = t.tx.QueryRowContext(ctx, `INSERT INTO owned_uploads(conversation_id,upload_id,owner,size,digest,expires)
 SELECT ?,?,?,?,?,? WHERE NOT EXISTS(SELECT 1 FROM owned_uploads WHERE conversation_id=? AND upload_id=?)
 RETURNING upload_id`, p.ConversationID, p.UploadID, owner, p.Size, digest, now.Add(ownedUploadTTL).Unix(), p.ConversationID, p.UploadID).Scan(&p.UploadID)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrOwnedNotFound
		}
		return err
	}))
}

func (s *Server) WriteOwnedUpload(ctx context.Context, owner string, p methods.ConversationWriteUpload) error {
	if p.Offset < 0 || len(p.Bytes) == 0 || len(p.Bytes) > ownedInlineBytes {
		return ErrOwnedPayloadConflict
	}
	return OwnedStorageError(s.withOwnedTx(ctx, p.ConversationID, func(t *OwnedTx) error {
		u, err := t.upload(owner, p.UploadID)
		if err != nil {
			return err
		}
		if s.ownedUploadCipher == nil {
			return ErrOwnedNotFound
		}
		if p.Offset < u.written {
			var prior []byte
			err := t.tx.QueryRowContext(ctx, `SELECT data FROM owned_upload_chunks WHERE conversation_id=? AND upload_id=? AND offset=?`,
				t.id, p.UploadID, p.Offset).Scan(&prior)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrOwnedPayloadConflict
			}
			if err != nil {
				return err
			}
			prior, err = readOwnedUploadChunk(s.ownedUploadCipher, t.id, p.UploadID, p.Offset, prior)
			if err == nil && !bytes.Equal(prior, p.Bytes) {
				return ErrOwnedPayloadConflict
			}
			return err
		}
		if u.finished || p.Offset != u.written || int64(len(p.Bytes)) > u.total-p.Offset {
			return ErrOwnedPayloadConflict
		}
		if err := t.checkUploadTarget(); err != nil {
			return err
		}
		if err := t.checkPayloadSpace(int64(len(p.Bytes))); err != nil {
			return err
		}
		encrypted := s.ownedUploadCipher.Seal(nil, nil, p.Bytes, ownedUploadChunkIdentity(t.id, p.UploadID, p.Offset))
		if _, err := t.tx.ExecContext(ctx, `INSERT INTO owned_upload_chunks VALUES(?,?,?,?)`, t.id, p.UploadID, p.Offset, encrypted); err != nil {
			return err
		}
		_, err = t.tx.ExecContext(ctx, `UPDATE owned_uploads SET written=written+? WHERE conversation_id=? AND upload_id=?`, len(p.Bytes), t.id, p.UploadID)
		return err
	}))
}

func (s *Server) FinishOwnedUpload(ctx context.Context, owner string, p methods.ConversationFinishUpload) (methods.ConversationFinishUploadResult, error) {
	var out methods.ConversationFinishUploadResult
	digest, err := decodeOwnedDigest(p.Digest)
	if err != nil {
		return out, err
	}
	err = s.withOwnedTx(ctx, p.ConversationID, func(t *OwnedTx) error {
		u, err := t.upload(owner, p.UploadID)
		if err != nil {
			return err
		}
		if u.total != u.written || !bytes.Equal(u.digest, digest) {
			return ErrOwnedPayloadConflict
		}
		if u.finished {
			return nil
		}
		if err := t.checkUploadTarget(); err != nil {
			return err
		}
		if err := t.verifyUpload(s.ownedUploadCipher, p.UploadID, u); err != nil {
			return err
		}
		_, err = t.tx.ExecContext(ctx, `UPDATE owned_uploads SET finished=1 WHERE conversation_id=? AND upload_id=?`, t.id, p.UploadID)
		return err
	})
	if err == nil {
		out.Handle = p.UploadID
	}
	return out, OwnedStorageError(err)
}

// ReleaseOwnedUploads expires abandoned buffers. On disconnect the host can
// release the endpoint's unfinished buffers; completed uploads keep their TTL
// so a lost finish acknowledgement is retryable.
func (s *Server) ReleaseOwnedUploads(ctx context.Context, owner string) error {
	_, err := s.store.db.ExecContext(ctx, `DELETE FROM owned_uploads WHERE expires<=?
 OR (?<>'' AND owner=? AND finished=0)`, time.Now().Unix(), owner, owner)
	return OwnedStorageError(err)
}

// ReadOwnedUpload streams a verified upload to a consumer in a read snapshot.
// Use a bounded decoder before command admission, then persist admitted blocks
// with the command. Upload TTL is independent of accepted turns and receipts.
func (s *Server) ReadOwnedUpload(ctx context.Context, id, owner, handle string, dst io.Writer) error {
	tx, err := s.store.snapshots.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	t := OwnedTx{ctx: ctx, tx: tx, id: id}
	u, err := t.upload(owner, handle)
	if err != nil {
		return err
	}
	if !u.finished {
		return ErrOwnedNotFound
	}
	return t.walkUpload(s.ownedUploadCipher, handle, u, dst)
}

type ownedUpload struct {
	digest         []byte
	total, written int64
	finished       bool
}

func (t *OwnedTx) upload(owner, handle string) (ownedUpload, error) {
	var u ownedUpload
	err := t.tx.QueryRowContext(t.ctx, `SELECT digest,size,written,finished FROM owned_uploads
 WHERE conversation_id=? AND upload_id=? AND owner=? AND expires>?`, t.id, handle, owner, time.Now().Unix()).Scan(&u.digest, &u.total, &u.written, &u.finished)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrOwnedNotFound
	}
	return u, err
}

func (t *OwnedTx) checkUploadTarget() error {
	var readOnly bool
	err := t.tx.QueryRowContext(t.ctx, `SELECT c.archived OR coalesce(o.read_only,0) FROM conversations c
 LEFT JOIN owned_summary o ON o.conversation_id=c.id WHERE c.id=?`, t.id).Scan(&readOnly)
	if errors.Is(err, sql.ErrNoRows) || readOnly {
		return ErrOwnedNotFound
	}
	return err
}

func (t *OwnedTx) verifyUpload(aead cipher.AEAD, id string, u ownedUpload) error {
	h := sha256.New()
	if err := t.walkUpload(aead, id, u, h); err != nil {
		return err
	}
	if !bytes.Equal(h.Sum(nil), u.digest) {
		return ErrOwnedPayloadConflict
	}
	return nil
}

func (t *OwnedTx) walkUpload(aead cipher.AEAD, id string, u ownedUpload, dst io.Writer) error {
	rows, err := t.tx.QueryContext(t.ctx, `SELECT offset,data FROM owned_upload_chunks
 WHERE conversation_id=? AND upload_id=? ORDER BY offset`, t.id, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	var written int64
	for rows.Next() {
		var offset int64
		var raw []byte
		if err := rows.Scan(&offset, &raw); err != nil {
			return err
		}
		raw, err = readOwnedUploadChunk(aead, t.id, id, offset, raw)
		if err != nil {
			return err
		}
		if offset != written || len(raw) == 0 || int64(len(raw)) > u.total-written {
			return ErrOwnedCorruptPayload
		}
		n, err := dst.Write(raw)
		if err != nil {
			return err
		}
		if n != len(raw) {
			return io.ErrShortWrite
		}
		written += int64(n)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if written != u.total {
		return ErrOwnedCorruptPayload
	}
	return nil
}

func (t *OwnedTx) readUploadPayload(aead cipher.AEAD, owner, id string, offset int64, length int) (methods.ConversationReadPayloadResult, error) {
	out := methods.ConversationReadPayloadResult{Bytes: []byte{}}
	u, err := t.upload(owner, id)
	if err != nil {
		return out, err
	}
	if !u.finished {
		return out, ErrOwnedNotFound
	}
	if offset > u.total {
		return out, ErrOwnedPayloadConflict
	}
	out.Total, out.Digest = u.total, hex.EncodeToString(u.digest)
	end := min(offset+int64(length), u.total)
	if offset == end {
		return out, nil
	}
	rows, err := t.tx.QueryContext(t.ctx, `SELECT offset,data FROM owned_upload_chunks
 WHERE conversation_id=?1 AND upload_id=?2 AND offset>=(
  SELECT max(offset) FROM owned_upload_chunks WHERE conversation_id=?1 AND upload_id=?2 AND offset<=?3
 ) AND offset<?4 ORDER BY offset`, t.id, id, offset, end)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	at := offset
	for rows.Next() {
		var start int64
		var raw []byte
		if err := rows.Scan(&start, &raw); err != nil {
			return out, err
		}
		raw, err = readOwnedUploadChunk(aead, t.id, id, start, raw)
		if err != nil {
			return out, err
		}
		if start > at || at >= start+int64(len(raw)) {
			return out, ErrOwnedCorruptPayload
		}
		out.Bytes = append(out.Bytes, raw[at-start:min(int64(len(raw)), end-start)]...)
		at = offset + int64(len(out.Bytes))
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	if at != end {
		return out, ErrOwnedCorruptPayload
	}
	return out, nil
}

func decodeOwnedDigest(value string) ([]byte, error) {
	digest, err := hex.DecodeString(value)
	if err != nil || len(digest) != sha256.Size || hex.EncodeToString(digest) != value {
		return nil, ErrOwnedPayloadConflict
	}
	return digest, nil
}

func (t *OwnedTx) checkPayloadSpace(size int64) error {
	var pages, maxPages, pageSize, freePages int64
	for _, p := range []struct {
		pragma string
		value  *int64
	}{
		{"page_count", &pages}, {"max_page_count", &maxPages}, {"page_size", &pageSize}, {"freelist_count", &freePages},
	} {
		if err := t.tx.QueryRowContext(t.ctx, "PRAGMA "+p.pragma).Scan(p.value); err != nil {
			return OwnedStorageError(err)
		}
	}
	if (maxPages-pages+freePages)*pageSize < size+ownedRecoveryReserve {
		return ErrOwnedStorageFull
	}
	rows, err := t.tx.QueryContext(t.ctx, `PRAGMA database_list`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var index int
		var name, path string
		if err := rows.Scan(&index, &name, &path); err != nil {
			return err
		}
		if name == "main" && path != "" {
			available, err := ownedAvailableBytes(path)
			if err != nil {
				return fmt.Errorf("checking owned database space: %w", err)
			}
			if available < uint64(size+ownedRecoveryReserve) {
				return ErrOwnedStorageFull
			}
			break
		}
	}
	return rows.Err()
}

func ownedUploadChunkIdentity(id, upload string, offset int64) []byte {
	return fmt.Appendf(nil, "%q:%q:%d", id, upload, offset)
}

func readOwnedUploadChunk(aead cipher.AEAD, id, upload string, offset int64, bytes []byte) ([]byte, error) {
	if aead == nil {
		return nil, ErrOwnedNotFound
	}
	clear, err := aead.Open(nil, nil, bytes, ownedUploadChunkIdentity(id, upload, offset))
	if err != nil {
		return nil, ErrOwnedCorruptPayload
	}
	return clear, nil
}

// PreflightOwnedAdmission reserves recovery headroom before accepting a new
// external operation. expectedBytes includes encoded command/event overhead.
func (t *OwnedTx) PreflightOwnedAdmission(expectedBytes int64) error {
	if expectedBytes < 0 || expectedBytes > methods.ConversationMaxSeq {
		return ErrOwnedPayloadTooLarge
	}
	return t.checkPayloadSpace(expectedBytes)
}
