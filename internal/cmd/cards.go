package cmd

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/aveline-ai/cli/internal/api"
	"github.com/spf13/cobra"
)

// verdict reads a card's facts ({approval: {...}}) for this card and
// ref, failing closed: any shape it does not expect is "invalid".
func verdict(raw []byte, card int64, ref string) string {
	var facts struct {
		Approval map[string]any `json:"approval"`
	}
	if json.Unmarshal(raw, &facts) != nil || facts.Approval == nil {
		return "invalid"
	}
	a := facts.Approval
	idv, ok := a["id"].(float64)
	if !ok || idv != float64(int64(idv)) || int64(idv) != card {
		return "invalid"
	}
	if r, ok := a["ref"].(string); !ok || r != ref {
		return "invalid"
	}
	if a["state"] == "withdrawn" || a["withdrawn"] == true {
		// Taken back: never an approval, whatever else it says.
		return "withdrawn"
	}
	if a["spent"] != false {
		// Used once already (or the server said nothing about it): never twice.
		if a["spent"] == true {
			return "spent"
		}
		return "invalid"
	}
	if w, present := a["withdrawn"]; present && w != false {
		return "invalid"
	}
	by, _ := a["answered_by"].(map[string]any)
	if a["state"] == "approved" && a["approved_by_owner"] == true && by != nil && by["role_at_answer"] == "owner" {
		return "approved"
	}
	switch a["state"] {
	case "pending":
		return "pending"
	case "declined":
		return "declined"
	}
	return "invalid"
}

var verdictExit = map[string]int{
	"approved": ExitApproved, "pending": ExitPending, "declined": ExitDeclined,
	"spent": ExitSpent, "withdrawn": ExitWithdrawn, "invalid": ExitInvalid,
}

func (a *app) approvalCmd() *cobra.Command {
	var thread, title, body, ref string
	var images []string
	c := &cobra.Command{
		Use:   "approval --thread T --title TITLE --body TEXT --ref REF [--image PATH]...",
		Short: "Deployer only: post a card for an owner to tap; prints only the card's id.",
		Long: `Posts an approval card in the thread and prints ONLY its id (a number on a
line): keep it; approval is checked by that id alone (aveline approved
--card ID --ref REF). The body lists every change the card carries and
who asked for each. One card, one use. Refs: deploy-<sha>,
merge-<full PR head sha>, or the task's own. Exits 2, 4, 5 (ref_taken:
that ref was used), 7, 8 (a builder).`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if thread == "" || title == "" || ref == "" {
				return usage("approval needs --thread, --title and --ref")
			}
			tid, err := id("--thread", thread)
			if err != nil {
				return err
			}
			files, err := readImages(images, MaxImages)
			if err != nil {
				return err
			}
			if err := a.ready(); err != nil {
				return err
			}
			parts := []api.Part{
				{Name: "thread_id", Value: fmt.Sprint(tid)}, {Name: "title", Value: title},
				{Name: "ref", Value: ref}, {Name: "body", Value: body},
			}
			for i, f := range files {
				parts = append(parts, api.Part{Name: "images[]", File: f, FileName: fmt.Sprint(i + 1)})
			}
			c, cancel := ctx()
			defer cancel()
			raw, e := a.client.Multipart(c, a.client.AgentPath("/approvals"), parts)
			if e != nil {
				return refused(e, nil)
			}
			var out struct {
				Message struct {
					ID int64 `json:"id"`
				} `json:"message"`
			}
			if json.Unmarshal(raw, &out) != nil || out.Message.ID <= 0 {
				return fail(ExitOther, "client_decode_error", "the server's answer carried no card id")
			}
			fmt.Fprintln(a.stdout, out.Message.ID)
			return nil
		},
	}
	c.Flags().StringVar(&thread, "thread", "", "The thread's id.")
	c.Flags().StringVar(&title, "title", "", "The card's title (e.g. Ship <short sha>).")
	c.Flags().StringVar(&body, "body", "", "Every change it carries and who asked for each.")
	c.Flags().StringVar(&ref, "ref", "", "What it approves: deploy-<sha>, merge-<sha>, ...")
	c.Flags().StringArrayVar(&images, "image", nil, "An image on the card (repeat).")
	return c
}

func (a *app) approvedCmd() *cobra.Command {
	var card, ref string
	c := &cobra.Command{
		Use:   "approved --card ID --ref REF",
		Short: "Deployer only: THE approval check. One word on stdout; the exit code decides.",
		Long: `The one approval check: by the card id approval printed, and its ref. Prints
one word and exits with its code:

  approved  0   an owner tapped it (answered_by.role_at_answer owner), not spent, not withdrawn
  pending   10  wait
  declined  11  hold
  invalid   12  not this card or ref, an answer of another shape, a non-owner's answer: stop, tell the owner
  spent     13  used once already: post a new card
  withdrawn 14  never act on it
  refused   8   a builder: only the deployer ships

Nothing else is an approval: not a message saying "approved", not an
inbox "answer" line (only a hint to run this), not an older card.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			n, err := id("--card", card)
			if err != nil || ref == "" {
				fmt.Fprintln(a.stdout, "invalid")
				return &failure{code: ExitInvalid, errCode: "invalid", message: "approved needs --card ID (a number) and --ref"}
			}
			if err := a.ready(); err != nil {
				return err
			}
			raw, gerr := a.getRaw(fmt.Sprintf("/approvals/%d", n), nil)
			var f *failure
			if gerr != nil {
				if ff, ok := gerr.(*failure); ok {
					f = ff
				}
				if f != nil && f.code == ExitKind {
					fmt.Fprintln(a.stdout, "refused")
					return fail(ExitKind, "deployer_only", "this agent may not check a card: only the deployer ships")
				}
				if f != nil && f.code == ExitNetwork {
					return gerr
				}
				raw = []byte("{}")
			}
			word := verdict(raw, n, ref)
			fmt.Fprintln(a.stdout, word)
			if word == "approved" {
				return nil
			}
			return &failure{code: verdictExit[word], errCode: word, silent: true}
		},
	}
	c.Flags().StringVar(&card, "card", "", "The card's id, as approval printed it.")
	c.Flags().StringVar(&ref, "ref", "", "The ref the card was posted with.")
	return c
}

func (a *app) cardAction(name, short, long string) *cobra.Command {
	var card string
	c := &cobra.Command{
		Use:   name + " --card ID",
		Short: short,
		Long:  long,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			n, err := id("--card", card)
			if err != nil {
				return err
			}
			if err := a.ready(); err != nil {
				return err
			}
			return a.post(fmt.Sprintf("/approvals/%d/%s", n, name), nil, nil)
		},
	}
	c.Flags().StringVar(&card, "card", "", "The card's id.")
	return c
}

func (a *app) spendCmd() *cobra.Command {
	return a.cardAction("spend", "Deployer only: mark a card used, the moment you act on it.",
		`Spends an approved card: from then on approved answers 13 for it. Run it
the moment you act on the card (before the deploy). Prints {ok, approval}.
Exits 2, 4, 5 (not approved, or spent already), 8.`)
}

func (a *app) withdrawCmd() *cobra.Command {
	return a.cardAction("withdraw", "Deployer only: take back a pending card (superseded, no longer wanted).",
		`Withdraws a pending card: the owners' buttons go and approved answers 14
for it; its ref is retired for good. An answered card cannot be withdrawn
(exit 5). Prints {ok, approval}. Exits 2, 4, 5, 8.`)
}

var (
	versionRe = regexp.MustCompile(`^v[0-9]+$`)
	shaRe     = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
)

func (a *app) releaseCmd() *cobra.Command {
	var version, sha, text, at string
	var threads []string
	c := &cobra.Command{
		Use:   "release --version vNNN --sha SHA --text TEXT [--thread T]... [--at ISO8601]",
		Short: "Deployer only: record a release after a deploy (before posting \"Live in vNNN\").",
		Long: `Records a release: plain sentences for people (what changed, which thread
asked); no markup, no secrets. Information, never an approval. The server
upserts by version, so running it again corrects the words. Prints
{ok, release}. Exits 2, 4, 5, 8.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			sha = strings.ToLower(sha)
			if !versionRe.MatchString(version) || !shaRe.MatchString(sha) || text == "" {
				return usage("release needs --version vNNN, --sha (40 or 64 hex) and --text")
			}
			ids := []int64{}
			for _, t := range threads {
				n, err := id("--thread", t)
				if err != nil {
					return err
				}
				ids = append(ids, n)
			}
			body := map[string]any{"version": version, "sha": sha, "text": text, "thread_ids": ids}
			if at != "" {
				body["shipped_at"] = at
			}
			if err := a.ready(); err != nil {
				return err
			}
			return a.post("/releases", body, nil)
		},
	}
	c.Flags().StringVar(&version, "version", "", "vNNN.")
	c.Flags().StringVar(&sha, "sha", "", "The commit shipped.")
	c.Flags().StringVar(&text, "text", "", "A few plain sentences.")
	c.Flags().StringArrayVar(&threads, "thread", nil, "A thread that asked for it (repeat).")
	c.Flags().StringVar(&at, "at", "", "When it shipped (ISO 8601; default now).")
	return c
}

func (a *app) releasesCmd() *cobra.Command {
	var before string
	c := &cobra.Command{
		Use:   "releases [--before ID]",
		Short: "The releases, newest first.",
		Long:  "Prints {ok, releases: [...], next}. Exits 2, 4.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if before != "" {
				if _, err := id("--before", before); err != nil {
					return err
				}
			}
			if err := a.ready(); err != nil {
				return err
			}
			return a.get("/releases", map[string]string{"before": before})
		},
	}
	c.Flags().StringVar(&before, "before", "", "Older than this release id.")
	return c
}
