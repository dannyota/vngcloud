package monitor

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strings"
	"testing"

	"danny.vn/vngcloud/internal/core"
)

func TestValidationDoesNotEchoInput(t *testing.T) {
	const canary = "CANARY98765"
	tests := []struct {
		name, leak string
		check      func() error
	}{
		{"channel", canary, func() error {
			_, e := (*Client)(nil).CreateChannel(context.Background(), &CreateChannelInput{Name: "name", Type: canary, Address: "address"})
			return e
		}},
		{"otp", canary, func() error {
			_, e := (*Client)(nil).SendChannelOTP(context.Background(), &SendChannelOTPInput{Type: canary, Address: "address"})
			return e
		}},
		{"duplicate-project", canary, func() error {
			c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"content":[{"id":"id","name":"CANARY98765"}],"currentPage":0,"pageSize":100,"totalElements":1,"totalPages":1}`))
			}))
			return c.refuseIfLogProjectNameExists(context.Background(), "test", canary)
		}},
		{"duplicate-alarm", canary, func() error {
			c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"lstData":[{"id":"id","name":"CANARY98765"}],"page":1,"pageSize":100,"totalItem":1,"totalPage":1}`))
			}))
			return c.refuseIfLogAlarmNameExists(context.Background(), "test", canary)
		}},
		{"class", canary, func() error {
			_, err := buildLogProjectOrderBody("test", &CreateLogProjectInput{Class: canary}, nil)
			return err
		}},
		{"class-retentions", canary, func() error {
			_, err := buildLogProjectOrderBody("test", &CreateLogProjectInput{Class: canary}, []LogProjectClass{{Name: canary, Status: LogProjectClassStatusActive, Retentions: []LogProjectRetention{{Amount: 1}, {Amount: 2}}}})
			return err
		}},
		{"retention", "12345", func() error {
			_, err := buildLogProjectOrderBody("test", &CreateLogProjectInput{Class: "class", RetentionDays: 12345}, []LogProjectClass{{Name: "class", Status: LogProjectClassStatusActive, Retentions: []LogProjectRetention{{Amount: 1}}}})
			return err
		}},
		{"alarm-update-kind", canary, func() error {
			c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"data":{"id":"CANARY98765","type":"OTHER"}}`))
			}))
			_, err := c.UpdateLogAlarm(context.Background(), &UpdateLogAlarmInput{AlarmID: canary, Description: ptrStr("new")})
			return err
		}},
		{"alarm-delete-kind", canary, func() error {
			c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"data":{"id":"CANARY98765","type":"OTHER"}}`))
			}))
			_, err := c.DeleteLogAlarm(context.Background(), &DeleteLogAlarmInput{AlarmID: canary})
			return err
		}},
		{"alarm-settling", canary, func() error {
			c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"data":{"id":"CANARY98765","type":"LOG","progressStatus":"CREATING"}}`))
			}))
			_, err := c.UpdateLogAlarm(context.Background(), &UpdateLogAlarmInput{AlarmID: canary, Description: ptrStr("new")})
			return err
		}},
		{"channel-webhook", canary, func() error {
			c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"lstData":[{"id":"CANARY98765","name":"name","address":"https://example.test","typeNotification":{"id":"type-webhook","name":"Webhook"}}],"page":1,"pageSize":10000,"totalPage":1,"totalItem":1}`))
			}))
			_, err := c.UpdateChannel(context.Background(), &UpdateChannelInput{ChannelID: canary, Name: ptrStr("new"), OTPRef: "ref-1", OTP: "111111"})
			return err
		}},
		{"price", "12345", func() error { return checkLogProjectMaxPrice("test", -12345) }},
		{"threshold", "+Inf", func() error { return checkLogAlarmThresholdValue("test", math.Inf(1)) }},
		{"alarm-empty", canary, func() error { return checkLogAlarmUpdatable("test", canary, &Alarm{}) }},
		{"alarm-incomplete", canary, func() error { return checkLogAlarmUpdatable("test", canary, &Alarm{Log: &LogAlarmDetail{}}) }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.check()
			if !errors.Is(err, core.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput: %v", err)
			}
			for e := err; e != nil; e = errors.Unwrap(e) {
				if strings.Contains(e.Error(), tc.leak) {
					t.Fatalf("error contains input: %v", e)
				}
			}
		})
	}
}
