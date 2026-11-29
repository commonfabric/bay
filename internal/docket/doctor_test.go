package docket

import "testing"

func TestDoctorFindingsReadsTheProblemsOfDoctorsJSON(t *testing.T) {
	got, err := DoctorFindings([]byte(`{"problems": [{"subject": "a", "problem": "x", "repair": "", "repaired": false},
		{"subject": "", "problem": "y", "repair": "z", "repaired": false}]}`))
	if err != nil || len(got) != 2 || got[0].Text() != "a: x" || got[1].Text() != "y (repair: z)" {
		t.Fatalf("DoctorFindings = %+v, %v", got, err)
	}
	if got, err := DoctorFindings([]byte(`{"problems": []}`)); err != nil || len(got) != 0 {
		t.Fatalf("no problems: DoctorFindings = %v, %v", got, err)
	}
	if _, err := DoctorFindings([]byte("usage: docket ...")); err == nil {
		t.Fatal("output that is not JSON gave no error")
	}
}
