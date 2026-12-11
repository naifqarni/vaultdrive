// Command kcrealms load-tests one Keycloak server with many realms, the way
// vaultdrive uses it: one realm per customer organization, each with Drive's
// client, people, an admin group and a team group with subgroups
// (docs/loadtest-keycloak.md).
//
// It adds realms in steps and, after each step, measures what grows with the
// number of realms: making a realm, Drive's per-minute sync of every realm
// (internal/server/org_realm.go and org_realm_groups.go), signing in, and
// the console's list of realms. Run it against a throwaway Keycloak only: it
// makes realms named lt-0001 and up, and -clean deletes them.
//
//	go run ./tools/kcrealms -url http://127.0.0.1:8180 -steps 100,200,300,400,500
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"log"
	"math/rand/v2"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/naifqarni/vaultdrive/internal/keycloak"
)

func main() {
	base := flag.String("url", "http://127.0.0.1:8180", "Keycloak's address")
	clientID := flag.String("client", "vaultdrive-admin", "master realm service account")
	secret := flag.String("secret", "kc-secret", "its secret")
	stepsFlag := flag.String("steps", "100,200,300,400,500", "realm counts to measure at")
	users := flag.Int("users", 20, "people per realm")
	teams := flag.Int("teams", 3, "team subgroups per realm")
	clean := flag.Bool("clean", false, "delete the lt- realms and stop")
	syncOnly := flag.Int("sync-only", 0, "only time a sync of this many existing realms, with -workers at once")
	workers := flag.Int("workers", 1, "realms synced at once with -sync-only (Drive syncs 4)")
	flag.Parse()

	ctx := context.Background()
	kc := &keycloak.Client{URL: *base, ClientID: *clientID, Secret: *secret, HTTP: &http.Client{Timeout: 5 * time.Minute}}
	raw := &rawClient{base: *base, clientID: *clientID, secret: *secret}
	if *clean {
		for i := 1; i <= 9999; i++ {
			if err := kc.RealmExists(ctx, realmName(i)); err != nil {
				break
			}
			if err := kc.DeleteRealm(ctx, realmName(i)); err != nil {
				log.Fatal(err)
			}
		}
		return
	}
	if *syncOnly > 0 {
		start := time.Now()
		next := make(chan int)
		done := make(chan struct{})
		for range *workers {
			go func() {
				for i := range next {
					syncOne(ctx, kc, realmName(i))
				}
				done <- struct{}{}
			}()
		}
		for i := 1; i <= *syncOnly; i++ {
			next <- i
		}
		close(next)
		for range *workers {
			<-done
		}
		fmt.Printf("synced %d realms, %d at a time, in %s\n", *syncOnly, *workers, ms(time.Since(start)))
		return
	}
	var steps []int
	for _, s := range strings.Split(*stepsFlag, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(s))
		if err != nil || n <= 0 {
			log.Fatalf("bad step %q", s)
		}
		steps = append(steps, n)
	}
	fmt.Println("| Realms | Make one realm (mean) | Sync all realms | Sync one realm (p50 / p95) | Sign-in (p50 / p95) | List realms |")
	fmt.Println("| ---: | ---: | ---: | ---: | ---: | ---: |")
	made := 0
	for _, n := range steps {
		start := time.Now()
		for made < n {
			made++
			if err := makeRealm(ctx, kc, raw, made, *users, *teams); err != nil {
				log.Fatalf("realm %d: %v", made, err)
			}
		}
		makeMean := time.Since(start) / time.Duration(max(1, n-prevStep(steps, n)))
		syncAll, perRealm := syncAll(ctx, kc, made)
		signIns := signIn(raw, made, 50)
		list := timeIt(func() error { _, err := raw.get("/admin/realms?briefRepresentation=true"); return err })
		fmt.Printf("| %d | %s | %s | %s / %s | %s / %s | %s |\n", n, ms(makeMean), ms(syncAll), ms(pct(perRealm, 50)), ms(pct(perRealm, 95)),
			ms(pct(signIns, 50)), ms(pct(signIns, 95)), ms(list))
	}
}

func prevStep(steps []int, n int) int {
	prev := 0
	for _, s := range steps {
		if s == n {
			return prev
		}
		prev = s
	}
	return prev
}

func realmName(i int) string { return fmt.Sprintf("lt-%04d", i) }

func userEmail(realm string, j int) string { return fmt.Sprintf("user%02d@%s.test", j, realm) }

const password = "Load-test-password-1"

// makeRealm makes a realm as Drive does, then fills it.
func makeRealm(ctx context.Context, kc *keycloak.Client, raw *rawClient, i, users, teams int) error {
	realm := realmName(i)
	if err := kc.CreateRealm(ctx, keycloak.RealmSpec{Name: realm, DisplayName: "Load test " + realm}); err != nil {
		return err
	}
	raw.token = "" // rights in the new realm
	if _, err := kc.CreateClient(ctx, realm, keycloak.ClientSpec{ClientID: "vaultdrive", RedirectURIs: []string{"https://drive.example/cb"}}); err != nil {
		return err
	}
	// Signing in by password for the measurement only.
	if _, err := raw.post("/admin/realms/"+realm+"/clients", map[string]any{"clientId": "load-test", "publicClient": true,
		"directAccessGrantsEnabled": true, "standardFlowEnabled": false}); err != nil {
		return err
	}
	ids := make([]string, users)
	for j := range users {
		id, err := kc.CreateUser(ctx, realm, keycloak.User{Username: userEmail(realm, j), Email: userEmail(realm, j), Enabled: true, EmailVerified: true,
			FirstName: "User", LastName: strconv.Itoa(j)}, "")
		if err != nil {
			return err
		}
		if _, err := raw.put("/admin/realms/"+realm+"/users/"+id+"/reset-password", map[string]any{"type": "password", "value": password, "temporary": false}); err != nil {
			return err
		}
		ids[j] = id
	}
	admins, err := raw.post("/admin/realms/"+realm+"/groups", map[string]any{"name": "drive-admins"})
	if err != nil {
		return err
	}
	for _, id := range ids[:2] {
		if _, err := raw.put("/admin/realms/"+realm+"/users/"+id+"/groups/"+admins, nil); err != nil {
			return err
		}
	}
	parent, err := raw.post("/admin/realms/"+realm+"/groups", map[string]any{"name": "drive-teams"})
	if err != nil {
		return err
	}
	for k := range teams {
		child, err := raw.post("/admin/realms/"+realm+"/groups/"+parent+"/children", map[string]any{"name": fmt.Sprintf("Team %d", k)})
		if err != nil {
			return err
		}
		for j := k; j < users; j += teams {
			if _, err := raw.put("/admin/realms/"+realm+"/users/"+ids[j]+"/groups/"+child, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

// syncAll makes the calls Drive's sync makes for every realm, one realm
// after another as Drive does.
func syncAll(ctx context.Context, kc *keycloak.Client, n int) (time.Duration, []time.Duration) {
	start := time.Now()
	var per []time.Duration
	for i := 1; i <= n; i++ {
		realm := realmName(i)
		per = append(per, syncOne(ctx, kc, realm))
	}
	return time.Since(start), per
}

// syncOne makes the calls Drive's sync makes for one realm.
func syncOne(ctx context.Context, kc *keycloak.Client, realm string) time.Duration {
	return timeIt(func() error {
		if _, err := kc.Users(ctx, realm); err != nil {
			return err
		}
		if _, err := kc.GroupMembers(ctx, realm, "drive-admins"); err != nil {
			return err
		}
		g, err := kc.TopGroup(ctx, realm, "drive-teams")
		if err != nil {
			return err
		}
		children, err := kc.SubGroups(ctx, realm, g.ID, 500)
		if err != nil {
			return err
		}
		for _, c := range children {
			if _, err := kc.Members(ctx, realm, c.ID); err != nil {
				return err
			}
		}
		return nil
	})
}

// signIn times password sign-ins of people in random realms.
func signIn(raw *rawClient, n, samples int) []time.Duration {
	var out []time.Duration
	for range samples {
		realm := realmName(1 + rand.IntN(n))
		out = append(out, timeIt(func() error {
			form := url.Values{"grant_type": {"password"}, "client_id": {"load-test"}, "username": {userEmail(realm, rand.IntN(5))}, "password": {password}}
			res, err := http.PostForm(raw.base+"/realms/"+realm+"/protocol/openid-connect/token", form)
			if err != nil {
				return err
			}
			defer res.Body.Close()
			io.Copy(io.Discard, res.Body)
			if res.StatusCode != 200 {
				return fmt.Errorf("sign-in: %s", res.Status)
			}
			return nil
		}))
	}
	return out
}

func timeIt(f func() error) time.Duration {
	start := time.Now()
	if err := f(); err != nil {
		log.Fatal(err)
	}
	return time.Since(start)
}

func pct(d []time.Duration, p int) time.Duration {
	if len(d) == 0 {
		return 0
	}
	s := append([]time.Duration{}, d...)
	sort.Slice(s, func(i, j int) bool { return s[i] < s[j] })
	return s[min(len(s)-1, len(s)*p/100)]
}

func ms(d time.Duration) string {
	if d >= 10*time.Second {
		return fmt.Sprintf("%.1f s", d.Seconds())
	}
	return fmt.Sprintf("%d ms", d.Milliseconds())
}

// rawClient makes the admin calls the keycloak package has no use for.
type rawClient struct {
	base, clientID, secret string
	token                  string
}

func (r *rawClient) auth() error {
	if r.token != "" {
		return nil
	}
	res, err := http.PostForm(r.base+"/realms/master/protocol/openid-connect/token", url.Values{"grant_type": {"client_credentials"},
		"client_id": {r.clientID}, "client_secret": {r.secret}})
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var t struct {
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(res.Body).Decode(&t); err != nil || t.AccessToken == "" {
		return fmt.Errorf("token: %s %v", res.Status, err)
	}
	r.token = t.AccessToken
	return nil
}

func (r *rawClient) call(method, p string, body any) (string, error) {
	if err := r.auth(); err != nil {
		return "", err
	}
	var in io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		in = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, r.base+p, in)
	req.Header.Set("Authorization", "Bearer "+r.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	data, _ := io.ReadAll(res.Body)
	if res.StatusCode == 401 {
		r.token = ""
		return r.call(method, p, body)
	}
	if res.StatusCode >= 300 {
		return "", fmt.Errorf("%s %s: %s %s", method, p, res.Status, data)
	}
	loc := res.Header.Get("Location")
	if i := strings.LastIndex(loc, "/"); i >= 0 {
		return loc[i+1:], nil
	}
	return string(data), nil
}

func (r *rawClient) get(p string) (string, error)         { return r.call(http.MethodGet, p, nil) }
func (r *rawClient) post(p string, b any) (string, error) { return r.call(http.MethodPost, p, b) }
func (r *rawClient) put(p string, b any) (string, error)  { return r.call(http.MethodPut, p, b) }
func init()                                               { log.SetOutput(os.Stderr) }
