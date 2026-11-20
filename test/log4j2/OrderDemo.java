package com.example;

import java.io.IOException;
import java.net.ConnectException;
import org.apache.logging.log4j.LogManager;
import org.apache.logging.log4j.Logger;
import org.apache.logging.log4j.ThreadContext;

/** One node of the system under test: logs a start, a warning, a multi-line message and a failure. */
public class OrderDemo {
    private static final Logger log = LogManager.getLogger("com.example.OrderService");

    public static void main(String[] args) throws Exception {
        String node = System.getProperty("logcreel.node");
        ThreadContext.put("trace.id", "trace-" + node);
        ThreadContext.put("tenant", "acme");
        log.info("Started OrderService on {}", node);
        Thread.sleep(Long.getLong("demo.pause", 0L));
        log.warn("Connection pool is low on {}", node);
        log.info("Order 778 accepted\nitems: 3\ntotal: 42.00");
        log.debug("not sent: the root logger is at info");
        try {
            place();
        } catch (IllegalStateException e) {
            log.error("Order 778 failed on " + node, e);
        }
        log.info("Finished on {}", node);
        LogManager.shutdown();
    }

    static void place() {
        try {
            connect();
        } catch (IOException e) {
            throw new IllegalStateException("pool exhausted", e);
        }
    }

    static void connect() throws IOException {
        throw new ConnectException("Connection refused");
    }
}
