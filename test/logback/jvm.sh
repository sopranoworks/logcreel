#!/bin/sh
# Runs inside the JVM container: fetches Logback, logstash-logback-encoder
# and what they need, compiles the demo, and runs it as two nodes at
# once. logback.xml is the sample the skill ships
# (skills/logcreel/senders/logback/logback.xml), copied unchanged: the
# project and the node come from the two -Dlogcreel.* properties.
set -eu
logback=$1
encoder=$2
slf4j=$3
jackson=$4
work=/tmp/logcreel-e2e
mkdir -p "$work/lib" "$work/classes"
cd "$work"

java -version 2>&1
java /repo/test/logback/Fetch.java "$work/lib" \
    "ch.qos.logback:logback-classic:$logback" \
    "ch.qos.logback:logback-core:$logback" \
    "org.slf4j:slf4j-api:$slf4j" \
    "net.logstash.logback:logstash-logback-encoder:$encoder" \
    "com.fasterxml.jackson.core:jackson-databind:$jackson" \
    "com.fasterxml.jackson.core:jackson-core:$jackson" \
    "com.fasterxml.jackson.core:jackson-annotations:$jackson"
cp /repo/skills/logcreel/senders/logback/logback.xml "$work/classes/"
cmp /repo/skills/logcreel/senders/logback/logback.xml "$work/classes/logback.xml"
javac -cp "$work/lib/*" -d "$work/classes" /repo/test/logback/OrderDemo.java

cp="$work/classes:$work/lib/*"
java -Dlogcreel.project=e2e -Dlogcreel.node=node-a -Ddemo.pause=4000 \
    -cp "$cp" com.example.OrderDemo &
a=$!
java -Dlogcreel.project=e2e -Dlogcreel.node=node-b -Ddemo.pause=4000 \
    -cp "$cp" com.example.OrderDemo &
b=$!
wait "$a"
wait "$b"
echo "jvm: both nodes finished"
