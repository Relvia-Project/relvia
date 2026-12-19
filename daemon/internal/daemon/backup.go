// SPDX-License-Identifier: GPL-3.0-or-later

package daemon

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"git.drakia.xyz/Relvia/relvia/daemon/internal/api"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/control"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/identity"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/secretfile"
	"git.drakia.xyz/Relvia/relvia/daemon/internal/store"
)

// backups serves identity.export and identity.import.
type backups struct {
	fr      *friends
	dataDir string
	restart func()
}

func (b *backups) register(srv *control.Server) {
	srv.Register("identity.export", b.export)
	srv.Register("identity.import", b.importBackup)
}

func (b *backups) export(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	req, err := decode[api.IdentityExportParams](p)
	if err != nil {
		return nil, err
	}
	name, _, err := loadFriendSettings(ctx, b.fr.db)
	if err != nil {
		return nil, err
	}
	bk := identity.Backup{Key: b.fr.id.Private, Name: name, CreatedAt: time.Now()}
	friends, err := b.fr.db.Friends(ctx)
	if err != nil {
		return nil, err
	}
	for _, f := range friends {
		bk.Friends = append(bk.Friends, identity.BackupFriend{PublicKey: f.PublicKey, Name: f.Name,
			Nickname: f.Nickname, Addresses: f.Addresses, UploadLimit: f.UploadLimit, DownloadLimit: f.DownloadLimit})
	}
	blocked, err := b.fr.db.BlockedPeers(ctx)
	if err != nil {
		return nil, err
	}
	for _, p := range blocked {
		bk.Blocked = append(bk.Blocked, identity.BackupPeer{PublicKey: p.PublicKey, Name: p.Name})
	}
	data, err := bk.Encode(req.Passphrase)
	if err != nil {
		return nil, err
	}
	return api.IdentityExport{Data: string(data), Fingerprint: b.fr.id.ID.Fingerprint(),
		Encrypted: req.Passphrase != "", Friends: len(bk.Friends)}, nil
}

func (b *backups) importBackup(ctx context.Context, _ *control.Session, p json.RawMessage) (any, error) {
	req, err := decode[api.IdentityImportParams](p)
	if err != nil {
		return nil, err
	}
	bk, err := identity.DecodeBackup([]byte(req.Data), req.Passphrase)
	switch {
	case errors.Is(err, identity.ErrNeedPassphrase) && req.DryRun:
		return api.IdentityImport{NeedsPassphrase: true}, nil
	case errors.Is(err, identity.ErrNeedPassphrase), errors.Is(err, identity.ErrPassphrase):
		return nil, control.InvalidParams("%s", err.Error())
	case err != nil:
		return nil, control.InvalidParams("%s", err.Error())
	}
	newID := bk.ID()
	out := api.IdentityImport{ID: newID.String(), Fingerprint: newID.Fingerprint(), Name: bk.Name,
		CreatedAt: bk.CreatedAt.UTC(), Friends: len(bk.Friends), Blocked: len(bk.Blocked),
		Same: newID == b.fr.id.ID}
	have, err := b.fr.db.Friends(ctx)
	if err != nil {
		return nil, err
	}
	known := map[identity.PeerID]bool{}
	for _, f := range have {
		known[f.ID] = true
	}
	var add []store.Friend
	for _, f := range bk.Friends {
		id := identity.IDFromKey(ed25519.PublicKey(f.PublicKey))
		if known[id] || id == newID {
			continue
		}
		known[id] = true
		add = append(add, store.Friend{ID: id, PublicKey: f.PublicKey, Name: f.Name, Nickname: f.Nickname,
			Addresses: f.Addresses, AddedAt: time.Now(), UploadLimit: f.UploadLimit, DownloadLimit: f.DownloadLimit})
	}
	out.NewFriends = len(add)
	if req.DryRun || (out.Same && len(add) == 0 && len(bk.Blocked) == 0) {
		return out, nil
	}

	// The key first: if anything after fails, the friends can be imported
	// again, but a half-imported key would be worse.
	if !out.Same {
		keyPath := filepath.Join(b.dataDir, identityKeyFile)
		old := filepath.Join(b.dataDir, "identity-key-"+b.fr.id.ID.Fingerprint()+".pem")
		if err := copyFile(keyPath, old); err != nil {
			return nil, err
		}
		if err := identity.SaveKey(keyPath, bk.Key); err != nil {
			return nil, err
		}
		if bk.Name != "" {
			if err := b.fr.db.SetSetting(ctx, settingName, bk.Name); err != nil {
				return nil, err
			}
		}
	}
	for _, f := range add {
		if err := b.fr.db.AddFriend(ctx, f); err != nil && !errors.Is(err, store.ErrExists) {
			return nil, err
		}
		if f.UploadLimit != 0 || f.DownloadLimit != 0 {
			if err := b.fr.db.SetFriendLimits(ctx, f.ID, f.UploadLimit, f.DownloadLimit); err != nil {
				return nil, err
			}
		}
	}
	for _, p := range bk.Blocked {
		id := identity.IDFromKey(ed25519.PublicKey(p.PublicKey))
		if known[id] || id == newID {
			continue // a friend here; blocking would remove them
		}
		if err := b.fr.db.Block(ctx, store.BlockedPeer{ID: id, PublicKey: p.PublicKey, Name: p.Name,
			BlockedAt: time.Now()}); err != nil {
			return nil, err
		}
	}
	out.Restarting = true
	b.restart()
	return out, nil
}

// copyFile copies src to dst (owner-only), keeping an existing dst.
func copyFile(src, dst string) error {
	if _, err := os.Stat(dst); err == nil {
		return nil
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return secretfile.Write(dst, data)
}
