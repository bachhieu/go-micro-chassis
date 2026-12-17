package main

import "fmt"

const bashCompletion = `# bash completion of chassis. Load it with:
#   source <(chassis completion bash)
_chassis() {
  local cur=${COMP_WORDS[COMP_CWORD]}
  COMPREPLY=()
  if [ "$COMP_CWORD" -eq 1 ]; then
    COMPREPLY=($(compgen -W "generate config doctor completion version help" -- "$cur"))
  elif [ "$COMP_CWORD" -eq 2 ]; then
    case ${COMP_WORDS[1]} in
      generate) COMPREPLY=($(compgen -W "http-handler consumer migration" -- "$cur")) ;;
      config) COMPREPLY=($(compgen -W "docs" -- "$cur")) ;;
      completion) COMPREPLY=($(compgen -W "bash" -- "$cur")) ;;
    esac
  fi
}
complete -o default -F _chassis chassis
`

func (c *cli) completion(args []string) error {
	if len(args) != 1 || args[0] != "bash" {
		return usagef("usage: chassis completion bash")
	}
	fmt.Fprint(c.out, bashCompletion)
	return nil
}
