package aiiospkg

import (
	"strings"
	"testing"
)

// CheckMemberPath IS THE GRAMMAR MEMBERS RUNS. For each name, a tree
// holding it under install-root/ lays out (Members) exactly when
// CheckMemberPath takes it, so a stage that calls CheckMemberPath refuses
// no name the archive takes and takes no name it refuses.
func TestCheckMemberPathAgreesWithMembers(t *testing.T) {
	for _, name := range []string{
		"schemas/echo_in.json", "checks/tone-16k.wav", "LICENSE", "a+b_c-d.e",
		"schemas/echo_in.", "schemas/con.json", "NUL", "lpt1.txt", "com9",
		"schemas/./a.json", "schemas/../a.json", "schemas//a.json", "a b.json",
		"täil.wav", strings.Repeat("x", 255), strings.Repeat("x", 256),
	} {
		tree := NewTree("org.example.p-0.1.0")
		tree.Add("install-root/"+name, []byte("x"))
		_, membersErr := tree.Members()
		checkErr := CheckMemberPath(name)
		if (membersErr == nil) != (checkErr == nil) {
			t.Errorf("%.40q: Members says %v, CheckMemberPath says %v", name, membersErr, checkErr)
		}
	}
}
