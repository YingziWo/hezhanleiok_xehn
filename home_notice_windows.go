package main

import (
	"errors"
	"fmt"
)

type homeNoticeKind uint8

const (
	homeNoticeNone homeNoticeKind = iota
	homeNoticeNoEndpoint
	homeNoticeHostOffline
)

type homeNotice struct {
	kind      homeNoticeKind
	selection string
}

func (m *natModel) clearHomeNotice() {
	if m != nil {
		m.notice = homeNotice{}
	}
}

func (m *natModel) recordConnectFailure(err error, subscription bool) {
	if m == nil || err == nil {
		return
	}
	switch {
	case errors.Is(err, errHostOffline):
		m.notice = homeNotice{kind: homeNoticeHostOffline}
	case !subscription && errors.Is(err, errNoEndpointResource):
		selection := protoDisplayName(m.proto)
		if m.openvpn {
			selection += "+OpenVPN"
		} else if m.psiphon {
			selection += "+Psiphon"
		}
		m.notice = homeNotice{kind: homeNoticeNoEndpoint, selection: selection}
	default:
		m.clearHomeNotice()
	}
}

func (m *natModel) noticeActive() bool {
	return m != nil && m.notice.kind != homeNoticeNone
}

func (m *natModel) noticeMessage() string {
	if m == nil {
		return ""
	}
	switch m.notice.kind {
	case homeNoticeHostOffline:
		return errHostOffline.Error()
	case homeNoticeNoEndpoint:
		return fmt.Sprintf("%s：该协议或协议组合无可用资源，请换协议再试", m.notice.selection)
	default:
		return ""
	}
}
