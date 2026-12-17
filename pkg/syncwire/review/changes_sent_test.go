package review

import "testing"

func TestLastChangesSentAt(t *testing.T) {
	agent := func(id, verdict string, round int, at int64) Activity {
		return Activity{Kind: ActivitySubmitted, ActorKind: ActorAgent, ActorAgentSyncID: id, Verdict: verdict, Round: round, At: at}
	}
	user := func(verdict string, round int, at int64) Activity {
		return Activity{Kind: ActivitySubmitted, ActorKind: ActorUser, Verdict: verdict, Round: round, At: at}
	}
	reopened := Activity{Kind: ActivityReopened, ActorKind: ActorUser, Round: 1, At: 25}

	tests := map[string]struct {
		acts  []Activity
		round int
		want  int64
	}{
		"nothing sent yet":                                   {nil, 1, 0},
		"an approval sends nothing":                          {[]Activity{agent("a", VerdictApprove, 1, 10)}, 1, 0},
		"the first agent to ask for changes sends":           {[]Activity{agent("a", VerdictChanges, 1, 10)}, 1, 10},
		"a second agent in the same round is only recorded":  {[]Activity{agent("a", VerdictChanges, 1, 10), agent("b", VerdictChanges, 1, 20)}, 1, 10},
		"the user always sends":                              {[]Activity{agent("a", VerdictChanges, 1, 10), agent("b", VerdictChanges, 1, 20), user(VerdictChanges, 1, 30)}, 1, 30},
		"an agent after the user's verdict is only recorded": {[]Activity{user(VerdictApprove, 1, 10), agent("a", VerdictChanges, 1, 20)}, 1, 0},
		"earlier rounds do not count":                        {[]Activity{user(VerdictChanges, 1, 10)}, 2, 0},
		"after reopening an agent's changes are sent again":  {[]Activity{user(VerdictChanges, 1, 10), reopened, agent("a", VerdictChanges, 1, 30)}, 1, 30},
		"reopening does not forget what was sent before":     {[]Activity{user(VerdictChanges, 1, 10), reopened}, 1, 10},
		"the order of the given activities does not matter":  {[]Activity{agent("b", VerdictChanges, 1, 20), agent("a", VerdictChanges, 1, 10)}, 1, 10},
		"changes after every agent approved flip the status": {[]Activity{agent("a", VerdictApprove, 1, 10), agent("b", VerdictChanges, 1, 20)}, 1, 20},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := LastChangesSentAt(tt.acts, tt.round); got != tt.want {
				t.Fatalf("got %d, want %d", got, tt.want)
			}
		})
	}
}
