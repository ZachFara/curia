package config_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/ZachFara/curia/internal/config"
)

func TestSetAutoSkill(t *testing.T) {
	data, err := config.SetAutoSkill([]byte("[review]\nauto_skills = [\"simplify\"]\n"), "/src/api", "code-review", true)
	if err != nil {
		t.Fatal(err)
	}
	c, _, err := config.Resolve(config.Options{UserPath: writeConfig(t, string(data))})
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Review.AutoSkillsFor("/src/api"); !reflect.DeepEqual(got, []string{"simplify", "code-review"}) {
		t.Errorf("repo list = %v, want the global list plus code-review", got)
	}
	if got := c.Review.AutoSkillsFor("/src/other"); !reflect.DeepEqual(got, []string{"simplify"}) {
		t.Errorf("other repo = %v, want the global list", got)
	}
	if data, err = config.SetAutoSkill(data, "/src/api", "simplify", false); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"/src/api" = ["code-review"]`) {
		t.Errorf("switching simplify off left:\n%s", data)
	}
	if _, err = config.SetAutoSkill(nil, "src/api", "simplify", true); err == nil {
		t.Error("a relative repository path was accepted")
	}
	if _, err = config.SetAutoSkill(nil, "/src/api", "a b", true); err == nil {
		t.Error("a skill name with a space was accepted")
	}
}
