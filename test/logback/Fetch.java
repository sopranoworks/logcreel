import java.io.InputStream;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.nio.file.Paths;
import java.security.MessageDigest;

/** Downloads jars, given as group:artifact:version, from Maven Central into a directory and checks their SHA-1. */
public class Fetch {
    public static void main(String[] args) throws Exception {
        Path dir = Paths.get(args[0]);
        Files.createDirectories(dir);
        for (int i = 1; i < args.length; i++) {
            String[] c = args[i].split(":");
            String name = c[1] + "-" + c[2] + ".jar";
            String url = "https://repo1.maven.org/maven2/" + c[0].replace('.', '/') + "/" + c[1] + "/" + c[2] + "/" + name;
            byte[] jar = read(url);
            String want = new String(read(url + ".sha1"), StandardCharsets.US_ASCII).trim().split("\\s+")[0];
            StringBuilder got = new StringBuilder();
            for (byte b : MessageDigest.getInstance("SHA-1").digest(jar)) {
                got.append(String.format("%02x", b));
            }
            if (!want.equalsIgnoreCase(got.toString())) {
                throw new IllegalStateException(name + ": SHA-1 " + got + ", expected " + want);
            }
            Files.write(dir.resolve(name), jar);
            System.out.println("fetched " + name + " (" + jar.length + " bytes, sha1 " + got + ")");
        }
    }

    private static byte[] read(String url) throws Exception {
        try (InputStream in = URI.create(url).toURL().openStream()) {
            return in.readAllBytes();
        }
    }
}
