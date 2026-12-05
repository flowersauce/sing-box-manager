_sbm() {
    local candidate
    COMPREPLY=()
    while IFS= read -r candidate; do
        [[ $candidate == "${COMP_WORDS[COMP_CWORD]}"* ]] && COMPREPLY+=("$candidate")
    done < <(command sbm __complete "${COMP_WORDS[@]:1:COMP_CWORD-1}")
}
complete -o default -F _sbm sbm
