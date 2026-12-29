#!/bin/bash
cd /Users/nasyuu/Code/mcp_ssh-wt/qa-b6d133b
mkdir -p /tmp/qa-b6/load
( go test -count=10 -run '^(TestNewSessionAppliesLoginProfile|TestSessionAsyncRelay|TestSessionAsyncUploadLeaseEpoch|TestSwitchedSessionPreview|TestSwitchedSessionEdit|TestSwitchedSessionStructuredEdit|TestSwitchedSessionEditApprovalBoundToDigest|TestSwitchedSessionTransferSync|TestSwitchedSessionTransferRequiresVerifiedLayer|TestSwitchedSessionTransferAsyncPauseResume|TestSwitchedSessionTransferAsyncCleanup)$' -v ./internal/app > /tmp/qa-b6/load/app-10.txt 2>&1; echo "APP_EXIT=$?" >> /tmp/qa-b6/load/app-10.txt ) &
( go test -count=20 -run '^TestRunSwitchesUserWithPasswordAndMFA$' -v ./internal/login > /tmp/qa-b6/load/login-20.txt 2>&1; echo "LOGIN_EXIT=$?" >> /tmp/qa-b6/load/login-20.txt ) &
( go test -count=500 -run '^TestConcurrent_PublishersAndSubscribers$' ./internal/event > /tmp/qa-b6/load/event-500.txt 2>&1; echo "EVENT_EXIT=$?" >> /tmp/qa-b6/load/event-500.txt ) &
( go test -count=5 -run '^TestPOC03_MultiLevelLogin$' ./internal/termx > /tmp/qa-b6/load/poc03-5.txt 2>&1; echo "POC03_EXIT=$?" >> /tmp/qa-b6/load/poc03-5.txt ) &
wait
echo LOAD_ALL_DONE
