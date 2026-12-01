package network

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"danny.vn/vngcloud"
	"danny.vn/vngcloud/internal/core"
)

type waitCase struct {
	name         string
	delete       func(*Client) error
	deleteNoWait func(*Client) error
	id           string
	guard        string
	path         string
}

func waitHandler(c waitCase, wait func(http.ResponseWriter, *http.Request), waits *atomic.Int64, others *atomic.Int64) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodDelete:
			w.WriteHeader(map[string]int{"vpc": http.StatusOK, "rt": http.StatusAccepted}[c.name])
		case strings.HasSuffix(r.URL.Path, "/subnets"):
			_, _ = w.Write([]byte(`[]`))
		case r.URL.Path == "/v2/project-1/networks/vpc-1" && c.name == "rt":
			_, _ = w.Write([]byte(`{"id":"vpc-1","routeTableId":"rt-1"}`))
		case r.URL.Path == c.path:
			if waits.Add(1) == 1 {
				_, _ = w.Write([]byte(c.guard))
				return
			}
			wait(w, r)
		default:
			others.Add(1)
			http.NotFound(w, r)
		}
	})
}

func waitCases() []waitCase {
	return []waitCase{
		{
			name:  "vpc",
			id:    "vpc-1",
			path:  "/v2/project-1/networks/vpc-1",
			guard: `{"id":"vpc-1","status":"ACTIVE"}`,
			delete: func(c *Client) error {
				_, err := c.DeleteVPC(context.Background(), &DeleteVPCInput{VPCID: "vpc-1"})
				return err
			},
			deleteNoWait: func(c *Client) error {
				_, err := c.DeleteVPC(context.Background(), &DeleteVPCInput{VPCID: "vpc-1", NoWait: true})
				return err
			},
		},
		{
			name:  "rt",
			id:    "rt-2",
			path:  "/v2/project-1/route-table/rt-2",
			guard: routeTableJSON("rt-2", "custom", "ACTIVE", nil),
			delete: func(c *Client) error {
				_, err := c.DeleteRouteTable(context.Background(), &DeleteRouteTableInput{RouteTableID: "rt-2"})
				return err
			},
			deleteNoWait: func(c *Client) error {
				_, err := c.DeleteRouteTable(context.Background(), &DeleteRouteTableInput{RouteTableID: "rt-2", NoWait: true})
				return err
			},
		},
	}
}

func TestDeleteWaitsSettleOnlyOnEvidencedAbsence(t *testing.T) {
	over := `{"message":"` + strings.Repeat("x", 250) + ` ID"}`
	for _, tc := range waitCases() {
		bodies := []struct {
			name, body string
			settles    bool
		}{
			{"evidenced shape", absenceBody(tc.id), true},
			{"short message", `{"message":"not found"}`, false},
			{"other id", absenceBody("other-9"), false},
			{"id inside a longer token", absenceBody(tc.id + "-x"), false},
			{"extra key", strings.Replace(absenceBody(tc.id), `"message"`, `"code":404,"message"`, 1), false},
			{"over cap", strings.Replace(over, "ID", tc.id, 1), false},
			{"not json", "not found: " + tc.id + strings.Repeat(" ", 70), false},
			{"reflected credential", `{"message":"` + "decision-test-token" + ` ` + tc.id + ` is not here at all, nothing to see in this body"}`, false},
		}
		for _, b := range bodies {
			t.Run(tc.name+"/"+b.name, func(t *testing.T) {
				var waits, others atomic.Int64
				c := newDecisionTestClient(t, "project-1", waitHandler(tc, func(w http.ResponseWriter, _ *http.Request) {
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(b.body))
				}, &waits, &others))
				err := tc.delete(c)
				if b.settles {
					if err != nil || waits.Load() != 2 {
						t.Fatalf("err=%v waits=%d, want settled after one wait read", err, waits.Load())
					}
					return
				}
				if !errors.Is(err, ErrNotSettled) || core.IsNotFound(err) || vngcloud.IsNotFound(err) {
					t.Fatalf("err=%v, want unsettled and not NotFound", err)
				}
				if waits.Load() != 2 {
					t.Fatalf("waits=%d, want the wait to stop at the first unproven 404", waits.Load())
				}
			})
		}
	}
}

func TestDeleteWaitsRefuseRedirect(t *testing.T) {
	for _, tc := range waitCases() {
		t.Run(tc.name, func(t *testing.T) {
			var waits, others, followed atomic.Int64
			other := strings.Replace(tc.path, tc.id, "other-9", 1)
			c := newDecisionTestClient(t, "project-1", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == other {
					followed.Add(1)
					w.WriteHeader(http.StatusNotFound)
					_, _ = w.Write([]byte(absenceBody(tc.id)))
					return
				}
				waitHandler(tc, func(w http.ResponseWriter, r *http.Request) {
					http.Redirect(w, r, other, http.StatusTemporaryRedirect)
				}, &waits, &others).ServeHTTP(w, r)
			}))
			err := tc.delete(c)
			if !errors.Is(err, ErrNotSettled) || followed.Load() != 0 {
				t.Fatalf("err=%v followed=%d, want unsettled with the redirect target never requested", err, followed.Load())
			}
		})
	}
}

func TestDeleteWaitsPollThroughOrdinaryStates(t *testing.T) {
	for _, tc := range waitCases() {
		body := func(status string) string {
			if tc.name == "vpc" {
				return `{"id":"vpc-1","status":"` + status + `","extra":{"nested":true}}`
			}
			return routeTableJSON("rt-2", "custom", status, nil)
		}
		t.Run(tc.name+"/active then absent", func(t *testing.T) {
			var waits, others atomic.Int64
			c := newDecisionTestClient(t, "project-1", waitHandler(tc, func(w http.ResponseWriter, _ *http.Request) {
				if waits.Load() == 2 {
					_, _ = w.Write([]byte(body("DELETING")))
					return
				}
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(absenceBody(tc.id)))
			}, &waits, &others))
			if err := tc.delete(c); err != nil || waits.Load() != 3 {
				t.Fatalf("err=%v waits=%d", err, waits.Load())
			}
		})
		t.Run(tc.name+"/error", func(t *testing.T) {
			var waits, others atomic.Int64
			c := newDecisionTestClient(t, "project-1", waitHandler(tc, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(body("ERROR")))
			}, &waits, &others))
			if err := tc.delete(c); !errors.Is(err, ErrFailed) {
				t.Fatalf("err=%v, want ErrFailed", err)
			}
		})
		t.Run(tc.name+"/never absent", func(t *testing.T) {
			var waits, others atomic.Int64
			c := newDecisionTestClient(t, "project-1", waitHandler(tc, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(body("ACTIVE")))
			}, &waits, &others))
			if err := tc.delete(c); !errors.Is(err, ErrNotSettled) {
				t.Fatalf("err=%v, want ErrNotSettled", err)
			}
		})
	}
}

func TestDeleteWaitsRefuseMismatchedDetail(t *testing.T) {
	for _, tc := range waitCases() {
		t.Run(tc.name, func(t *testing.T) {
			var waits, others atomic.Int64
			c := newDecisionTestClient(t, "project-1", waitHandler(tc, func(w http.ResponseWriter, _ *http.Request) {
				if tc.name == "vpc" {
					_, _ = w.Write([]byte(`{"id":"vpc-9","status":"ACTIVE"}`))
					return
				}
				_, _ = w.Write([]byte(routeTableJSON("rt-9", "custom", "ACTIVE", nil)))
			}, &waits, &others))
			if err := tc.delete(c); !errors.Is(err, ErrNotSettled) || waits.Load() != 2 {
				t.Fatalf("err=%v waits=%d, want an unsettled stop on the first mismatched detail", err, waits.Load())
			}
		})
	}
}

func TestDeleteWaitsSettleWithDiscoveredProject(t *testing.T) {
	var waits, others atomic.Int64
	tc := waitCases()[0]
	c := newDecisionTestClient(t, "", waitHandler(tc, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(absenceBody(tc.id)))
	}, &waits, &others))
	if err := tc.delete(c); err != nil {
		t.Fatalf("err=%v", err)
	}
}

func TestDeletesFailClosedOffDefaultEndpoints(t *testing.T) {
	for _, tc := range waitCases() {
		t.Run(tc.name, func(t *testing.T) {
			var waits, others atomic.Int64
			c := withInstantSleep(newTestClient(t, waitHandler(tc, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(absenceBody(tc.id)))
			}, &waits, &others)))
			var api *core.APIError
			err := tc.delete(c)
			if !errors.As(err, &api) || api.Code != "InvalidResponse" || waits.Load() != 0 {
				t.Fatalf("err=%v waits=%d, want InvalidResponse before any read or write", err, waits.Load())
			}
		})
	}
}

func TestDeleteSubnetACLVanishCases(t *testing.T) {
	for _, tc := range []struct {
		name       string
		detail     int
		relist     string
		wantDelete bool
	}{
		{"500 and complete list omits", http.StatusInternalServerError, "omit", true},
		{"404 and complete list omits", http.StatusNotFound, "omit", true},
		{"404 and list still shows it", http.StatusNotFound, "show", false},
		{"500 and list still shows it", http.StatusInternalServerError, "show", false},
		{"404 and list fails", http.StatusNotFound, "fail", false},
		{"500 and list fails", http.StatusInternalServerError, "fail", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var deletes, lists atomic.Int64
			c := newTestClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodDelete:
					deletes.Add(1)
					w.WriteHeader(http.StatusOK)
				case strings.Contains(r.URL.Path, "/servers/subnets/"):
					_, _ = w.Write([]byte(`[]`))
				case strings.HasSuffix(r.URL.Path, "network-interfaces-elastic"), strings.HasSuffix(r.URL.Path, "virtualIpAddress"):
					_, _ = w.Write([]byte(`{"listData":[],"page":1,"pageSize":10000,"totalPage":1,"totalItem":0}`))
				case r.URL.Path == "/v2/project-1/network-acl/list":
					if lists.Add(1) == 1 || tc.relist == "show" {
						_, _ = w.Write([]byte(`{"listData":[{"uuid":"acl-1","name":"acl-name","networkId":"vpc-1"}],"page":1,"pageSize":10000,"totalPage":1,"totalItem":1}`))
						return
					}
					if tc.relist == "fail" {
						w.WriteHeader(http.StatusBadGateway)
						return
					}
					_, _ = w.Write([]byte(`{"listData":[],"page":1,"pageSize":10000,"totalPage":0,"totalItem":0}`))
				case r.URL.Path == "/v2/project-1/network-acl/acl-1":
					w.WriteHeader(tc.detail)
					_, _ = w.Write([]byte(absenceBody("acl-1")))
				default:
					_, _ = w.Write([]byte(`{"uuid":"subnet-1","status":"ACTIVE"}`))
				}
			}))
			_, err := c.DeleteSubnet(context.Background(), &DeleteSubnetInput{VPCID: "vpc-1", SubnetID: "subnet-1", NoWait: true})
			if tc.wantDelete {
				if err != nil || deletes.Load() != 1 {
					t.Fatalf("err=%v deletes=%d, want the evidenced skip and one DELETE", err, deletes.Load())
				}
				return
			}
			var api *core.APIError
			if err == nil || deletes.Load() != 0 || core.IsNotFound(err) || errors.Is(err, ErrNotSettled) || !errors.As(err, &api) || api.Code != "InvalidResponse" {
				t.Fatalf("err=%v deletes=%d, want InvalidResponse with no DELETE", err, deletes.Load())
			}
		})
	}
}
