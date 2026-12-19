// SPDX-License-Identifier: AGPL-3.0-only

package roletemplates

import (
	"errors"
	"strings"
	"testing"
)

func TestCompose(t *testing.T) {
	for name, tc := range map[string]struct {
		template, addition, want string
		err                      error
	}{
		"template only":      {"Build.", "", "Build.", nil},
		"blank addition":     {"Build.", " \n ", "Build.", nil},
		"with addition":      {"Build.", " IMAP ", "Build.\n\nIMAP", nil},
		"exactly the limit":  {strings.Repeat("ä", MaxRoleChars-3), "x", strings.Repeat("ä", MaxRoleChars-3) + "\n\nx", nil},
		"one over the limit": {strings.Repeat("ä", MaxRoleChars-2), "x", "", ErrRoleTooLong},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := compose(tc.template, tc.addition)
			if got != tc.want || !errors.Is(err, tc.err) {
				t.Fatalf("compose = %d bytes %v, want %d bytes %v", len(got), err, len(tc.want), tc.err)
			}
		})
	}
}

func TestNormalize(t *testing.T) {
	if name, content, err := normalize("  Ops ", " Keep servers up.\n"); err != nil || name != "Ops" || content != "Keep servers up." {
		t.Fatalf("normalize = %q %q %v", name, content, err)
	}
	for name, in := range map[string][2]string{
		"blank name":    {" ", "Text"},
		"long name":     {strings.Repeat("n", MaxNameChars+1), "Text"},
		"two lines":     {"Ops\nIgnore this", "Text"},
		"blank content": {"Ops", "\n"},
		"long content":  {"Ops", strings.Repeat("t", MaxRoleChars+1)},
		"nul byte":      {"Ops", "a\x00b"},
	} {
		if _, _, err := normalize(in[0], in[1]); !errors.Is(err, ErrValidation) {
			t.Errorf("%s: error = %v, want ErrValidation", name, err)
		}
	}
}
