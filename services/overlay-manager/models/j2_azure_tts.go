// This file is part of All-Chat.
// Copyright (C) 2026 caesarakalaeii
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program. If not, see <https://www.gnu.org/licenses/>.

package models

import "time"

// AzureTTSKey is a row of j2_azure_tts_keys (J2Stream fork, migration 901):
// the account's Azure Speech key, its region and the chosen neural voice.
// EncryptedKey is never serialised.
type AzureTTSKey struct {
	UserID       string    `json:"-"`
	EncryptedKey []byte    `json:"-"`
	Region       string    `json:"region"`
	Voice        string    `json:"voice"`
	UpdatedAt    time.Time `json:"updated_at"`
}
