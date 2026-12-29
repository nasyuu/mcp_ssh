# Conservative line estimate. A line must hit every nonempty block touching
# code on it. Input is Go's atomic profile, grouped by file.
function flush(    i) {
    for (i in hit) {
        lines[pkg]++
        covered[pkg] += hit[i]
        delete hit[i]
    }
}
NR == 1 && $0 == "mode: atomic" { next }
$2 == 0 { next }
{
    split($1, loc, /[:,]/)
    if (loc[1] != file) {
        flush()
        file = pkg = loc[1]
        sub("/[^/]+$", "", pkg)
        path = file
        if (!sub(/^mssh\//, "", path) || path ~ /\.\.\//) exit 1
        count = 0
        while ((status = getline source < path) > 0) code[++count] = source
        close(path)
        if (status < 0) exit 1
    }
    split(loc[2], start, /[.]/)
    split(loc[3], stop, /[.]/)
    if (stop[1] > count) exit 1
    for (i = start[1]+0; i <= stop[1]; i++) {
        line = code[i]
        if (i == stop[1]) line = substr(line, 1, stop[2]-1)
        if (i == start[1]) line = substr(line, start[2])
        if (line ~ /^[[:space:]{}();,]*(\/\/.*)?$/) continue
        if (!(i in hit) || !$3) hit[i] = ($3 > 0)
    }
}
END {
    flush()
    for (p in lines) {
        printf "%s %d/%d %.1f%%\n", p, covered[p], lines[p], 100*covered[p]/lines[p]
        n += lines[p]
        k += covered[p]
    }
    if (!n) exit 1
    printf "total %d/%d %.1f%%\n", k, n, 100*k/n
}
