#!/bin/sh
# Runs inside the JVM container: fetches Log4j2, compiles the demo, and
# runs it as two nodes at once, then once more with logcreel.run set.
# The template and log4j2.xml are the files the skill ships
# (skills/logcreel/senders/log4j2/), copied unchanged.
set -eu
version=$1
work=/tmp/logcreel-e2e
mkdir -p "$work/lib" "$work/classes"
cd "$work"

java -version 2>&1
java /repo/test/log4j2/Fetch.java "$work/lib" "$version"
cp /repo/skills/logcreel/senders/log4j2/LogCreelLayout.json /repo/skills/logcreel/senders/log4j2/log4j2.xml "$work/classes/"
cmp /repo/skills/logcreel/senders/log4j2/LogCreelLayout.json "$work/classes/LogCreelLayout.json"
cmp /repo/skills/logcreel/senders/log4j2/log4j2.xml "$work/classes/log4j2.xml"
javac -cp "$work/lib/*" -d "$work/classes" /repo/test/log4j2/OrderDemo.java

cp="$work/classes:$work/lib/*"
java -Dlogcreel.project=e2e -Dlogcreel.node=node-a -Dlogcreel.service=orders -Ddemo.pause=4000 \
    -cp "$cp" com.example.OrderDemo &
a=$!
java -Dlogcreel.project=e2e -Dlogcreel.node=node-b -Dlogcreel.service=billing -Ddemo.pause=4000 \
    -cp "$cp" com.example.OrderDemo &
b=$!
wait "$a"
wait "$b"

java -Dlogcreel.project=e2e -Dlogcreel.node=node-c -Dlogcreel.run=par1 \
    -cp "$cp" com.example.OrderDemo
echo "jvm: all three runs finished"
