// Copyright (C) 2026 The Nebla contributors
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

package httpapi

import (
	"context"

	"github.com/nebla-cloud/nebla/internal/apigen"
	"github.com/nebla-cloud/nebla/internal/mail"
	"github.com/nebla-cloud/nebla/internal/mailsettings"
)

func (s *server) GetAdminSettingsEmail(ctx context.Context, _ apigen.GetAdminSettingsEmailRequestObject) (apigen.GetAdminSettingsEmailResponseObject, error) {
	out, err := s.emailSettings(ctx)
	if err != nil {
		return nil, err
	}
	return apigen.GetAdminSettingsEmail200JSONResponse(out), nil
}

func (s *server) PutAdminSettingsEmail(ctx context.Context, req apigen.PutAdminSettingsEmailRequestObject) (apigen.PutAdminSettingsEmailResponseObject, error) {
	if err := s.deps.MailSettings.Save(ctx, emailInput(req.Body)); err != nil {
		return nil, err
	}
	out, err := s.emailSettings(ctx)
	if err != nil {
		return nil, err
	}
	return apigen.PutAdminSettingsEmail200JSONResponse(out), nil
}

func (s *server) DeleteAdminSettingsEmail(ctx context.Context, _ apigen.DeleteAdminSettingsEmailRequestObject) (apigen.DeleteAdminSettingsEmailResponseObject, error) {
	if err := s.deps.MailSettings.Remove(ctx); err != nil {
		return nil, err
	}
	return apigen.DeleteAdminSettingsEmail204Response{}, nil
}

// PostAdminSettingsEmailTest sends only to the signed-in admin's own address.
func (s *server) PostAdminSettingsEmailTest(ctx context.Context, req apigen.PostAdminSettingsEmailTestRequestObject) (apigen.PostAdminSettingsEmailTestResponseObject, error) {
	u, _ := UserFrom(ctx)
	if err := s.deps.MailSettings.Test(ctx, emailInput(req.Body), u.Email); err != nil {
		return nil, err
	}
	return apigen.PostAdminSettingsEmailTest204Response{}, nil
}

func (s *server) emailSettings(ctx context.Context) (apigen.EmailSettings, error) {
	v, err := s.deps.MailSettings.View(ctx)
	if err != nil {
		return apigen.EmailSettings{}, err
	}
	if v.Source == mailsettings.SourceNone {
		// The form starts from the usual submission settings.
		v.Port, v.Security = 587, mail.EncryptionStartTLS
	}
	return apigen.EmailSettings{
		Source: apigen.EmailSettingsSource(v.Source), Host: v.Host, Port: v.Port, Security: apigen.EmailSettingsSecurity(v.Security),
		Username: v.Username, From: v.From, PasswordSet: v.PasswordSet, EnvAvailable: v.EnvAvailable, NeedsPassword: v.NeedsPassword,
	}, nil
}

func emailInput(b *apigen.EmailSettingsInput) mailsettings.Input {
	return mailsettings.Input{Host: b.Host, Port: b.Port, Security: mail.Encryption(b.Security), Username: b.Username, From: b.From,
		Password: b.Password}
}
