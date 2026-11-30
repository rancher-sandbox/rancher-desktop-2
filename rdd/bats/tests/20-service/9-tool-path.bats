load '../../helpers/load'

# Started from Finder, the app has only the system PATH, and rdd passes it on
# to the service.

@test 'service appends the Homebrew directories to PATH' {
    if ! is_macos; then
        skip 'The service changes PATH only on macOS.'
    fi
    rdd svc delete
    rdd svc create
    PATH=/usr/bin:/bin:/usr/sbin:/sbin rdd svc start
    run -0 grep '] PATH: ' "${RDD_STDERR_LOG}"
    assert_output --regexp '] PATH: /usr/bin:/bin:/usr/sbin:/sbin:/opt/homebrew/bin:/usr/local/bin$'
}
