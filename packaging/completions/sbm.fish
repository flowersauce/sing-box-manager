function __sbm_candidates
    set -l words (commandline -opc)
    command sbm __complete $words[2..-1]
end
complete -c sbm -a '(__sbm_candidates)'
