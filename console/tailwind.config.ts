import type { Config } from "tailwindcss";

const config: Config = {
  content: ["./app/**/*.{ts,tsx}", "./components/**/*.{ts,tsx}", "./lib/**/*.{ts,tsx}"],
  theme: {
    extend: {
      colors: {
        ink: "#0b1017",
        panel: "#121a24",
        line: "#243244",
        accent: "#5eead4",
      },
    },
  },
  plugins: [],
};
export default config;
