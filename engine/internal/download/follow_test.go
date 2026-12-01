package download

import "testing"

// follow takes part 1's folder as it is when it runs, not as the step read it,
// and part 1 with no folder never takes one from another part: a part whose
// folder went fell out of its set for good (.scratch/test-speed/issues/01).
func TestFollowTakesPart1AsItIsNow(t *testing.T) {
	t.Parallel()
	into, save := t.TempDir(), t.TempDir()
	env := &testEnv{}
	p1 := &Download{env: env, st: State{ID: "1", Dir: into, Filename: "a.part1.rar", Status: StatusCompleted, Folder: &Folder{On: true, Into: into}}}
	p2 := &Download{env: env, st: State{ID: "2", Dir: into, Filename: "a.part2.rar", Folder: &Folder{On: true, Into: into}}}
	stale := p1.partInfo()
	stale.into = "" // read before the user's folder reached part 1
	(&Set{}).follow(stale, map[int]partInfo{1: stale, 2: p2.partInfo()})
	if p2.st.Dir != into || p2.st.Folder.Into != into {
		t.Fatalf("part 2 is in %q, into %q; want %q", p2.st.Dir, p2.st.Folder.Into, into)
	}

	// Part 1 a file with no folder of its own yet (SetFolder reaches it after
	// the part the user changed): part 3 keeps its folder.
	p1.st.Folder.Into = ""
	p3 := &Download{env: env, st: State{ID: "3", Dir: save, Filename: "a.part3.rar", Folder: &Folder{On: true, Into: save}}}
	(&Set{}).follow(p1.partInfo(), map[int]partInfo{1: p1.partInfo(), 3: p3.partInfo()})
	if p3.st.Dir != save || p3.st.Folder.Into != save {
		t.Fatalf("part 3 is in %q, into %q; want %q", p3.st.Dir, p3.st.Folder.Into, save)
	}
}
